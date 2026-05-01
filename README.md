# AgentDeck

`AgentDeck` is a local desktop collaboration tool for multi-agent project workflows.

## Stack

- Desktop shell: Electron
- UI: React + TypeScript + Vite
- Business logic: Go sidecar
- Data: SQLite (`~/.agentdeck/agentdeck.db`)

## Supported tools

- Codex
- Claude Code
- OpenCode

> V1 uses a unified adapter contract and can run in a local CLI-detected mode.  
> If a tool CLI is missing, AgentDeck returns a simulated assistant response while preserving conversation history.

## Run

```bash
npm install
npm run dev
```

This starts:

1. Vite renderer on `http://localhost:5173`
2. Electron main process watcher
3. Electron app, which boots Go sidecar via `go run ./sidecar/cmd/agentdeckd`

## Build

```bash
npm run build
```

## Test

```bash
npm test
```

## Core capabilities (V1)

- Project management: create/import/list, list project sessions and teams
- Team management: create/list members/get project/fork team
- Member management: create/get/update/delete/send requirement
- Session management: list/open/history/send message/delete
- Soft delete: members and sessions use `deleted_at`

