# Contract: `homelab inbox` CLI

**Changed**: 2027-01-02. Moved to viktor/agent-inbox [`specs/001-agent-inbox/contracts/homelab-inbox-cli.md`](https://forgejo.viktorbarzin.me/viktor/agent-inbox/src/branch/master/specs/001-agent-inbox/contracts/homelab-inbox-cli.md), with the rest of the inbox (ADR-0001 there). The CLI is in infra's `homelab`; the lobby neither ships nor calls it. The lobby's one tie to it is the hand-off prompt (research R14), which names `homelab inbox read <id>` and `homelab inbox reply <id>`.
