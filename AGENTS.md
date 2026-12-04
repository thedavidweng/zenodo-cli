# zenodo-cli

Go/Cobra CLI (`zenodo`) for Zenodo/InvenioRDM records, files, search, guarded publication, and raw API access (`zenodo api`).

- Run `mise run gate` before every push (`hk.pkl` enforces this on `pre-push`).
- Keep this single root `AGENTS.md`; never add `CLAUDE.md`, `GEMINI.md`, `.cursorrules`, `.windsurfrules`, or `.clinerules`.
- Standards baseline: `thedavidweng/home` (`docs/standards.md`).
- Safety gates: mutations honor `--read-only`, `--dry-run`, and `--confirm`; see [GLOSSARY.md](GLOSSARY.md) for domain terms.
- Local guides: [engineering](docs/agents/engineering.md) · [testing](docs/agents/testing.md) · [workflow](docs/agents/workflow.md).
- Skills (reference only; install project-level via `npx skills add <pkg> -a codex`): `mattpocock/skills` (engineering/review), `emilkowalski/skills` (design/UI/motion), `thedavidweng/skills` (maintenance).
