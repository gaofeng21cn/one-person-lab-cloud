# OPL Serve Modular Stack Runtime (`runtime/serve-stack`)

Zero-dependency Python 3.12 building blocks implementing Phase C.1 of
[`docs/product/serve-modular-service-docker-ssot.md`](../../docs/product/serve-modular-service-docker-ssot.md):

- `serve_stack.auth_kit`: SQLite WAL `serve-auth-kit` (default `/var/lib/opl-serve/auth.db`),
  4 auth modes (`public_demo`, `invite_code`, `email_password` with `scrypt`,
  `external_oidc` PKCE `S256` helpers), invite-code lifecycle, atomic per-user
  daily request / token / storage quota middleware (`429` / `413`), isolated
  `/var/lib/opl-serve/tenants/<uid>/` path containment, pre-upgrade online
  backup snapshots, and `/_owner_admin` HTTP route handler isolated from C-end
  cookies and platform `CloudIdentity`.
- `serve_stack.code_exec`: Pluggable `CodeExecAdapter` with `DisabledCodeExecAdapter`
  (`none`), `ConstrainedLocalCodeExecAdapter` (`constrained_local`, scrubbed env,
  rlimits, timeout + process-group termination, network-socket block guard,
  atomic artifact copy), and `OpenSandboxHTTPAdapter` (`opensandbox_fabric`).
- `serve_stack.medical_review`: MAP review queue backed by SQLite WAL
  (`/var/lib/opl-serve/service.db`) enforcing `draft -> needs_review -> accepted`
  (plus `rejected`, `unsafe`, `unknown`, `superseded`) with human reviewer
  authorization and `PHIRedactor` structured log scrubbing.
- `serve_stack.templates`: Standard 4+1 template registry manifests for
  `medical-consult`, `research-studio`, `chat-copilot`, `task-report`, and
  `headless-api` aligned with
  `docs/spec/service-stack-profile.v1.schema.json` and SSOT §6.

## Verification

```bash
python3 -m unittest discover -s runtime/serve-stack/tests -v
```
