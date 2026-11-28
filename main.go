package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Reference struct {
	Path  string `json:"path"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	Text  string `json:"text"`
}
type Report struct {
	Revision    string      `json:"revision"`
	Requirement string      `json:"requirement"`
	Assessment  string      `json:"assessment"`
	References  []Reference `json:"references"`
}
type Check struct {
	Reference Reference `json:"reference"`
	Match     bool      `json:"match"`
	Status    string    `json:"status"`
	Reason    string    `json:"reason"`
}
type Receipt struct {
	Version      string  `json:"version"`
	Candidate    string  `json:"candidate"`
	ReportSHA256 string  `json:"report_sha256,omitempty"`
	Status       string  `json:"status"`
	Checks       []Check `json:"checks"`
	Error        string  `json:"error,omitempty"`
	Limitation   string  `json:"limitation"`
}

var oid = regexp.MustCompile("^[0-9a-f]{40}$")
var safePath = regexp.MustCompile("^[A-Za-z0-9._/-]+$")

const limit = 4 << 20
const version = "0.1.0"
const limitation = "Committed text reference integrity only; not semantic correctness, coverage, test execution provenance or acceptance. Only valid submitted JSON bytes are hashed; separate narrative and external evidence are not covered."

type capped struct {
	buf bytes.Buffer
	max int
}

func (b *capped) Write(p []byte) (int, error) {
	if len(p) > b.max-b.buf.Len() {
		return 0, errors.New("Git output exceeds limit")
	}
	return b.buf.Write(p)
}
func git(ctx context.Context, repo string, max int, args ...string) ([]byte, error) {
	child, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(child, "git", append([]string{"--no-replace-objects", "--literal-pathspecs", "-c", "protocol.allow=never", "-C", repo}, args...)...)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(e), "GIT_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=")
	b := &capped{max: max}
	cmd.Stdout = b
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 250 * time.Millisecond
	err := cmd.Run()
	if child.Err() != nil {
		return nil, child.Err()
	}
	if err != nil {
		return nil, err
	}
	return b.buf.Bytes(), nil
}
func validPath(p string) bool {
	return len(p) <= 1024 && safePath.MatchString(p) && !strings.HasPrefix(p, "/") && path.Clean(p) == p && p != "." && p != ".." && !strings.HasPrefix(p, "../")
}

// json.Valid checks syntax; reject unpaired escaped UTF-16 surrogates as well.
func scalarJSON(raw []byte) bool {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		n, _ := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		i += 4
		if n >= 0xdc00 && n <= 0xdfff {
			return false
		}
		if n >= 0xd800 && n <= 0xdbff {
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return false
			}
			m, e := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
			if e != nil || m < 0xdc00 || m > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return true
}
func object(raw []byte, keys ...string) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	t, e := d.Token()
	if e != nil || t != json.Delim('{') {
		return nil, errors.New("expected object")
	}
	allowed := map[string]bool{}
	for _, k := range keys {
		allowed[k] = true
	}
	result := map[string]json.RawMessage{}
	for d.More() {
		t, e = d.Token()
		if e != nil {
			return nil, e
		}
		k, ok := t.(string)
		if !ok || !allowed[k] {
			return nil, errors.New("unknown or incorrectly cased key")
		}
		if _, ok = result[k]; ok {
			return nil, errors.New("duplicate key")
		}
		var v json.RawMessage
		if e = d.Decode(&v); e != nil {
			return nil, e
		}
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return nil, errors.New("null field")
		}
		result[k] = v
	}
	if _, e = d.Token(); e != nil {
		return nil, e
	}
	if _, e = d.Token(); !errors.Is(e, io.EOF) {
		return nil, errors.New("trailing JSON")
	}
	if len(result) != len(keys) {
		return nil, errors.New("required field missing")
	}
	return result, nil
}
func parse(raw []byte) (Report, error) {
	var r Report
	if len(raw) > limit || !scalarJSON(raw) {
		return r, errors.New("expected bounded valid UTF-8 JSON with Unicode scalar strings")
	}
	o, e := object(raw, "revision", "requirement", "assessment", "references")
	if e != nil {
		return r, e
	}
	if json.Unmarshal(o["revision"], &r.Revision) != nil || json.Unmarshal(o["requirement"], &r.Requirement) != nil || json.Unmarshal(o["assessment"], &r.Assessment) != nil {
		return r, errors.New("expected string fields")
	}
	if strings.TrimSpace(r.Requirement) == "" {
		return r, errors.New("requirement missing")
	}
	switch r.Assessment {
	case "SCOPED_SUFFICIENT", "NEXT_CHECK", "CLARIFICATION", "INSUFFICIENT":
	default:
		return r, errors.New("unsupported assessment")
	}
	var refs []json.RawMessage
	if json.Unmarshal(o["references"], &refs) != nil || len(refs) > 100 {
		return r, errors.New("references must be array of at most 100 objects")
	}
	for i, v := range refs {
		q, e := object(v, "path", "start", "end", "text")
		if e != nil {
			return r, fmt.Errorf("reference %d: %w", i+1, e)
		}
		var f Reference
		if json.Unmarshal(q["path"], &f.Path) != nil || json.Unmarshal(q["start"], &f.Start) != nil || json.Unmarshal(q["end"], &f.End) != nil || json.Unmarshal(q["text"], &f.Text) != nil || !validPath(f.Path) || f.Start < 1 || f.End < f.Start {
			return r, fmt.Errorf("reference %d: invalid path/range/type", i+1)
		}
		r.References = append(r.References, f)
	}
	return r, nil
}
func receipt(candidate string) Receipt {
	return Receipt{Version: "2", Candidate: candidate, Status: "INVALID", Checks: []Check{}, Limitation: limitation}
}
func validate(repo, candidate string, raw []byte) (Receipt, int) {
	r := receipt(candidate)
	fail := func(status, msg string) (Receipt, int) { r.Status = status; r.Error = msg; return r, 2 }
	report, e := parse(raw)
	if e != nil {
		return fail("INVALID", e.Error())
	}
	if report.Revision != candidate {
		return fail("INVALID", "revision mismatch")
	}
	if oid.MatchString(candidate) {
		r.ReportSHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	read := func(args ...string) ([]byte, error) { return git(ctx, repo, 8192, args...) }
	if repo == "" {
		return fail("INVALID", "empty repository path")
	}
	format, e := read("rev-parse", "--show-object-format")
	if e != nil {
		return fail("UNAVAILABLE", "repository or Git object format unavailable")
	}
	if string(format) != "sha1\n" {
		return fail("UNSUPPORTED", "only SHA-1 repositories are supported")
	}
	if !oid.MatchString(candidate) {
		return fail("INVALID", "candidate must be a full lowercase SHA-1 commit ID")
	}
	shallow, e := read("rev-parse", "--is-shallow-repository")
	if e != nil {
		return fail("UNAVAILABLE", "repository completeness unavailable")
	}
	if string(shallow) != "false\n" {
		return fail("UNSUPPORTED", "shallow repositories are unsupported")
	}
	_, e = read("config", "--get-regexp", "^(extensions\\.partialclone|remote\\..*\\.promisor)$")
	if e == nil {
		return fail("UNSUPPORTED", "partial/promisor configuration is unsupported")
	}
	var exit *exec.ExitError
	if !errors.As(e, &exit) || exit.ExitCode() != 1 {
		return fail("UNAVAILABLE", "repository configuration unavailable")
	}
	alt, e := read("rev-parse", "--path-format=absolute", "--git-path", "objects/info/alternates")
	if e != nil {
		return fail("UNAVAILABLE", "object store path unavailable")
	}
	if _, e = os.Stat(strings.TrimSuffix(string(alt), "\n")); e == nil {
		return fail("UNSUPPORTED", "alternate object stores are unsupported")
	} else if !os.IsNotExist(e) {
		return fail("UNAVAILABLE", "object store check unavailable")
	}
	kind, e := read("cat-file", "-t", candidate)
	if e != nil {
		return fail("UNAVAILABLE", "candidate commit unavailable")
	}
	if string(kind) != "commit\n" {
		return fail("INVALID", "candidate is not a commit")
	}
	resolved, e := read("rev-parse", "--verify", candidate)
	if e != nil {
		return fail("UNAVAILABLE", "candidate identity unavailable")
	}
	if string(resolved) != candidate+"\n" {
		return fail("INVALID", "candidate identity is not canonical")
	}
	if len(report.References) == 0 {
		r.Status = "NO_REFERENCES"
		return r, 1
	}
	r.Status = "REFERENCES_MATCH"
	rank := map[string]int{"REFERENCES_MATCH": 0, "REFERENCE_MISMATCH": 1, "REFERENCE_MISSING": 2, "UNSUPPORTED": 3, "UNAVAILABLE": 4}
	for _, ref := range report.References {
		c := checkRef(ctx, repo, candidate, ref)
		status := map[string]string{"MATCH": "REFERENCES_MATCH", "MISMATCH": "REFERENCE_MISMATCH", "MISSING": "REFERENCE_MISSING", "UNSUPPORTED": "UNSUPPORTED", "UNAVAILABLE": "UNAVAILABLE"}[c.Status]
		if rank[status] > rank[r.Status] {
			r.Status = status
		}
		r.Checks = append(r.Checks, c)
	}
	if rank[r.Status] >= 3 {
		return r, 2
	}
	if rank[r.Status] > 0 {
		return r, 1
	}
	return r, 0
}
func checkRef(ctx context.Context, repo, candidate string, ref Reference) Check {
	c := Check{Reference: ref}
	done := func(status, reason string) Check {
		c.Status = status
		c.Match = status == "MATCH"
		c.Reason = reason
		return c
	}
	entry, e := git(ctx, repo, 8192, "ls-tree", "-z", "--full-tree", candidate, "--", ref.Path)
	if e != nil {
		return done("UNAVAILABLE", "tree read failed or timed out")
	}
	if len(entry) == 0 {
		return done("MISSING", "path absent at selected commit")
	}
	fields := strings.SplitN(strings.TrimSuffix(string(entry), "\x00"), "\t", 2)
	if len(fields) != 2 || fields[1] != ref.Path {
		return done("UNAVAILABLE", "unexpected tree response")
	}
	meta := strings.Fields(fields[0])
	if len(meta) != 3 || !oid.MatchString(meta[2]) {
		return done("UNAVAILABLE", "invalid tree metadata")
	}
	if (meta[0] != "100644" && meta[0] != "100755") || meta[1] != "blob" {
		return done("UNSUPPORTED", "not a regular committed file")
	}
	size, e := git(ctx, repo, 128, "cat-file", "-s", meta[2])
	if e != nil {
		return done("UNAVAILABLE", "blob size read failed or timed out")
	}
	n, e := strconv.ParseInt(strings.TrimSpace(string(size)), 10, 64)
	if e != nil || n < 0 {
		return done("UNAVAILABLE", "invalid blob size")
	}
	if n > limit {
		return done("UNSUPPORTED", "blob exceeds 4 MiB")
	}
	blob, e := git(ctx, repo, limit, "cat-file", "blob", meta[2])
	if e != nil || int64(len(blob)) != n {
		return done("UNAVAILABLE", "blob read failed, incomplete or timed out")
	}
	if !utf8.Valid(blob) || bytes.ContainsAny(blob, "\x00\r") {
		return done("UNSUPPORTED", "not a supported UTF-8 LF blob")
	}
	lines := strings.Split(strings.TrimSuffix(string(blob), "\n"), "\n")
	if len(blob) == 0 || ref.End > len(lines) {
		return done("MISMATCH", "range outside file")
	}
	if strings.Join(lines[ref.Start-1:ref.End], "\n") != ref.Text {
		return done("MISMATCH", "quoted text mismatch")
	}
	return done("MATCH", "exact committed text matches")
}
func run(args []string, out, errout io.Writer) int {
	usage := "usage: patchward-lite validate REPO FULL_SHA1 REPORT.json"
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(out, usage)
		fmt.Fprintln(out, limitation)
		return 0
	}
	if len(args) == 1 && args[0] == "--version" {
		fmt.Fprintln(out, version)
		return 0
	}
	if len(args) != 4 || args[0] != "validate" {
		fmt.Fprintln(errout, usage)
		return 2
	}
	r := receipt(args[2])
	code := 2
	info, e := os.Stat(args[3])
	switch {
	case e != nil:
		r.Status = "UNAVAILABLE"
		r.Error = "report file unavailable"
	case !info.Mode().IsRegular():
		r.Error = "report must be a regular file"
	case info.Size() > limit:
		r.Error = "report exceeds 4 MiB"
	default:
		f, e := os.Open(args[3])
		if e != nil {
			r.Status = "UNAVAILABLE"
			r.Error = "report open failed"
		} else {
			raw, e := io.ReadAll(io.LimitReader(f, limit+1))
			f.Close()
			if e != nil {
				r.Status = "UNAVAILABLE"
				r.Error = "report read failed"
			} else {
				r, code = validate(args[1], args[2], raw)
			}
		}
	}
	if e = json.NewEncoder(out).Encode(r); e != nil {
		fmt.Fprintln(errout, "receipt write failed")
		return 2
	}
	return code
}
func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
