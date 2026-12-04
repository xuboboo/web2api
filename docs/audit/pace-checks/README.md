# Pacing contract checks

These artifacts are versioned (unlike the earlier qa/ drafts) and are run by CI.

- `check.js` — static UI/config contract assertions.
- `audit.py` — fresh source audit rounds; each round re-reads files from disk and records SHA-256.
- `verify_runtime.py` — runtime single-engine contract check with hard assertions.

Build the binary from current HEAD before the runtime check:

```sh
go build -trimpath -ldflags='-s -w' -o "$TMP/w2a-auditfix.exe" .
W2A_BIN="$TMP/w2a-auditfix.exe" W2A_PASSWORD='...' python3 docs/audit/pace-checks/verify_runtime.py
```

The browser proof is in `browser-results.json` and the gate log in `gates.log`.
