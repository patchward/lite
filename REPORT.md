# Report and receipt contract v2

One JSON object, UTF-8, maximum 4 MiB. Exactly four required case-sensitive keys; each reference has exactly four required case-sensitive keys. No duplicate keys (including escaped equivalents), unknown keys, nulls, invalid Unicode scalar strings, trailing values, or implicit type conversions. Whitespace is allowed and affects the digest. References is an array of 0–100 objects. Integer line numbers are positive and inclusive; end >= start. Text is an exact string, including empty string for a blank line. Assessment is the reviewer's assertion, not the CLI's decision.

Example (replace the fictional SHA with the actual full commit):

    {
      "revision": "0123456789012345678901234567890123456789",
      "requirement": "Return a plant to available inventory on cancellation",
      "assessment": "NEXT_CHECK",
      "references": [
        {"path":"plants.txt","start":1,"end":1,"text":"available = 3"}
      ]
    }

Assessment choices: SCOPED_SUFFICIENT, NEXT_CHECK, CLARIFICATION, INSUFFICIENT. Requirement must be nonblank. Paths are clean root-relative ASCII letters, numbers, dot, underscore, slash, hyphen, at most 1024 bytes; no traversal. Quotes join inclusive LF lines with LF separators, no terminal delimiter except one needed to represent a final blank quoted line. Only regular committed UTF-8 LF blobs <=4 MiB without NUL or CR. Empty file has no lines. Symlinks, submodules, directories, binary/CRLF and other object formats unsupported. No partial/promisor, shallow or alternate object stores; trusted complete local Git only, no freshness claim relative to HEAD. No untrusted configuration or special files.

Command: patchward-lite validate REPO FULL_SHA1 REPORT.json. Full lowercase SHA-1 commit ID, not a symbolic ref/tag/abbreviation; revision must equal it. Git identity checked against repository format and commit type. Each Git call bounded to 3 seconds and capped output; overall Git context 30 seconds (process cleanup/output can add time). Errors are deliberately bounded, not raw Git stderr. No security sandbox claim.

Receipt JSON on stdout for validate (unless output fails); usage errors on stderr. Version 2. Per-reference status MATCH, MISMATCH (wrong quote or range outside file), MISSING (path absent), UNSUPPORTED (unsupported type/size/encoding), UNAVAILABLE (Git error/timeout). Match boolean is true only for MATCH. Invalid report has a reason in error; malformed references rejected before checking.

Exit 0 REFERENCES_MATCH; exit 1 NO_REFERENCES, REFERENCE_MISMATCH, REFERENCE_MISSING; exit 2 INVALID, UNAVAILABLE, UNSUPPORTED, invocation/output failure. With mixed results, unavailable > unsupported > missing > mismatch > match; all checks remain in receipt. Missing commit is UNAVAILABLE, not a wrong quote. A valid older chosen commit is not inherently stale. No finding or acceptance is inferred from unsupported/unavailable evidence.

report_sha256 is present only for a schema/value-valid report with revision equal to the supplied full lowercase SHA-1 string, and is SHA-256 of the exact submitted bytes, even if Git checks then fail. No digest on rejected schema, oversized/failed reads, non-SHA-1 identity, or revision disagreement. A syntactically valid report can still fail repository or commit identity checks. No separate narrative, external evidence, signature, coverage, semantic correctness or test provenance is covered. Keep receipts local; they repeat submitted quotes. Recompute after editing the saved JSON.
