package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidation(t *testing.T) {
	d := t.TempDir()
	g := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", d}, args...)...)
		b, e := c.CombinedOutput()
		if e != nil {
			t.Fatalf("%v: %s", e, b)
		}
		return strings.TrimSpace(string(b))
	}
	g("init", "-q", "--object-format=sha1")
	if e := os.WriteFile(filepath.Join(d, "plants.txt"), []byte("available = 3\nreserved = 1\n"), 0600); e != nil {
		t.Fatal(e)
	}
	g("add", "plants.txt")
	g("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
	rev := g("rev-parse", "HEAD")
	if e := os.WriteFile(filepath.Join(d, "plants.txt"), []byte("working tree only\n"), 0600); e != nil {
		t.Fatal(e)
	}
	good := Reference{"plants.txt", 1, 1, "available = 3"}
	for _, tc := range []struct {
		name, revision string
		refs           []Reference
		want           int
		status         string
	}{
		{"committed", rev, []Reference{good}, 0, "REFERENCES_MATCH"},
		{"stale", strings.Repeat("0", len(rev)), []Reference{good}, 2, "INVALID"},
		{"bad quote", rev, []Reference{{"plants.txt", 1, 1, "working tree only"}}, 1, "REFERENCE_MISMATCH"},
		{"range", rev, []Reference{{"plants.txt", 1, 3, "x"}}, 1, "REFERENCE_MISMATCH"},
		{"traversal", rev, []Reference{{"../plants.txt", 1, 1, "x"}}, 2, "INVALID"},
		{"missing", rev, []Reference{{"missing.txt", 1, 1, "x"}}, 1, "REFERENCE_MISSING"},
		{"empty", rev, []Reference{}, 1, "NO_REFERENCES"},
		{"multiline", rev, []Reference{{"plants.txt", 1, 2, "available = 3\nreserved = 1"}}, 0, "REFERENCES_MATCH"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(Report{tc.revision, "plant cancellation", "NEXT_CHECK", tc.refs})
			r, code := validate(d, rev, raw)
			if code != tc.want || r.Status != tc.status {
				t.Fatalf("got %d %+v", code, r)
			}
		})
	}
}

func TestStrict(t *testing.T) {
	rev := strings.Repeat("a", 40)
	good := fmt.Sprintf("{\"revision\":\"%s\",\"requirement\":\"plants\",\"assessment\":\"NEXT_CHECK\",\"references\":[{\"path\":\"plants.txt\",\"start\":1,\"end\":1,\"text\":\"a\"}]}", rev)
	if _, e := parse([]byte(good)); e != nil {
		t.Fatal(e)
	}
	for name, raw := range map[string]string{
		"duplicate":        strings.Replace(good, "\"requirement\":", "\"requirement\":\"other\",\"requirement\":", 1),
		"nested duplicate": strings.Replace(good, "\"start\":1", "\"start\":1,\"start\":1", 1),
		"case":             strings.Replace(good, "\"revision\"", "\"Revision\"", 1),
		"nested case":      strings.Replace(good, "\"path\"", "\"Path\"", 1),
		"unknown":          strings.Replace(good, "\"path\"", "\"extra\"", 1),
		"null":             strings.Replace(good, "\"start\":1", "\"start\":null", 1),
		"missing":          strings.Replace(good, ",\"end\":1", "", 1),
		"string number":    strings.Replace(good, "\"start\":1", "\"start\":\"1\"", 1),
		"fraction":         strings.Replace(good, "\"start\":1", "\"start\":1.0", 1),
		"null array":       strings.Replace(good, good[strings.Index(good, "["):len(good)-1], "null", 1),
		"wrong array":      strings.Replace(good, good[strings.Index(good, "["):len(good)-1], "{}", 1),
		"trailing":         good + " {}", "malformed": good[:len(good)-1],
		"surrogate": strings.Replace(good, "plants", "\\ud800", 1),
		"oversize":  good + strings.Repeat(" ", limit),
	} {
		t.Run(name, func(t *testing.T) {
			r, c := validate(".", rev, []byte(raw))
			if c != 2 || r.Status != "INVALID" || r.ReportSHA256 != "" {
				t.Fatalf("%d %+v", c, r)
			}
		})
	}
	if _, e := parse([]byte(strings.Replace(good, "plants", "\\ud83c\\udf31", 1))); e != nil {
		t.Fatal(e)
	}
}
func TestBoundaries(t *testing.T) {
	d := t.TempDir()
	g := func(args ...string) string {
		t.Helper()
		b, e := exec.Command("git", append([]string{"-C", d}, args...)...).CombinedOutput()
		if e != nil {
			t.Fatalf("%v %s", e, b)
		}
		return strings.TrimSpace(string(b))
	}
	g("init", "-q", "--object-format=sha1")
	for n, b := range map[string][]byte{"plants.txt": []byte("available = 3\n\nreserved = 1\n"), "crlf.txt": []byte("a\r\n"), "binary.txt": {0, 255}, "huge.txt": bytes.Repeat([]byte("a"), limit+1)} {
		if e := os.WriteFile(filepath.Join(d, n), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Symlink("plants.txt", filepath.Join(d, "link")); e != nil {
		t.Fatal(e)
	}
	g("add", ".")
	g("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
	rev := g("rev-parse", "HEAD")
	good := Reference{"plants.txt", 1, 1, "available = 3"}
	raw := func(refs []Reference) []byte {
		b, _ := json.Marshal(Report{rev, "Cancellation definitely works", "SCOPED_SUFFICIENT", refs})
		return b
	}
	b := raw([]Reference{good})
	r, c := validate(d, rev, b)
	if c != 0 || r.ReportSHA256 != fmt.Sprintf("%x", sha256.Sum256(b)) || r.Checks[0].Status != "MATCH" {
		t.Fatalf("%d %+v", c, r)
	}
	edited := append(append([]byte{}, b...), '\n')
	r, c = validate(d, rev, edited)
	if c != 0 || r.ReportSHA256 != fmt.Sprintf("%x", sha256.Sum256(edited)) {
		t.Fatal(r)
	}
	for _, tc := range []struct {
		ref    Reference
		status string
	}{
		{Reference{"crlf.txt", 1, 1, "a"}, "UNSUPPORTED"}, {Reference{"binary.txt", 1, 1, "a"}, "UNSUPPORTED"}, {Reference{"huge.txt", 1, 1, "a"}, "UNSUPPORTED"}, {Reference{"link", 1, 1, "a"}, "UNSUPPORTED"}, {Reference{"plants.txt", 2, 2, ""}, "MATCH"},
	} {
		r, c := validate(d, rev, raw([]Reference{tc.ref}))
		if r.Checks[0].Status != tc.status || (tc.status == "MATCH" && c != 0) || (tc.status == "UNSUPPORTED" && c != 2) {
			t.Fatalf("%d %+v", c, r)
		}
	}
	missing := strings.Repeat("0", 40)
	r, c = validate(d, missing, bytes.ReplaceAll(b, []byte(rev), []byte(missing)))
	if c != 2 || r.Status != "UNAVAILABLE" {
		t.Fatal(r)
	}
	r, c = validate(filepath.Join(d, "absent"), rev, b)
	if c != 2 || r.Status != "UNAVAILABLE" {
		t.Fatal(r)
	}
	refs := make([]Reference, 101)
	for i := range refs {
		refs[i] = good
	}
	r, c = validate(d, rev, raw(refs))
	if c != 2 || r.Status != "INVALID" {
		t.Fatal(r)
	}
	d2 := t.TempDir()
	if out, e := exec.Command("git", "-C", d2, "init", "-q", "--object-format=sha256").CombinedOutput(); e != nil {
		t.Fatalf("%v %s", e, out)
	}
	r, c = validate(d2, rev, b)
	if c != 2 || r.Status != "UNSUPPORTED" {
		t.Fatal(r)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()
	if _, e := git(ctx, d, 128, "rev-parse", "HEAD"); e == nil {
		t.Fatal("expected deadline")
	}
}

func TestGitBounds(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "git")
	t.Setenv("PATH", d+string(os.PathListSeparator)+os.Getenv("PATH"))
	if e := os.WriteFile(p, []byte("#!/bin/sh\nprintf '12345678901234567890'\n"), 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := git(context.Background(), d, 8, "ignored"); e == nil {
		t.Fatal("expected capped output error")
	}
	if e := os.WriteFile(p, []byte("#!/bin/sh\nexec sleep 5\n"), 0700); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, e := git(ctx, d, 8, "ignored"); e != context.DeadlineExceeded {
		t.Fatalf("expected deadline, got %v", e)
	}
	if time.Since(start) > time.Second {
		t.Fatal("timeout was not bounded")
	}
	t.Setenv("PATH", filepath.Join(d, "missing"))
	if _, e := git(context.Background(), d, 8, "ignored"); e == nil {
		t.Fatal("expected unavailable Git")
	}
}

func TestReleaseVersion(t *testing.T) {
	var out, errout bytes.Buffer
	if code := run([]string{"--version"}, &out, &errout); code != 0 || out.String() != "0.1.0\n" || errout.Len() != 0 {
		t.Fatalf("version: exit=%d stdout=%q stderr=%q", code, out.String(), errout.String())
	}
}
