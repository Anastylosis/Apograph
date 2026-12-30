# Apograph for LLM agents

This directory lets an AI assistant help you run Apograph: check the setup, show
what a run would bring over, explain what stayed behind, look into the quarantine.

The skill is [`skills/apograph/`](skills/apograph/SKILL.md), in the
[Agent Skills](https://agentskills.io) format: a `SKILL.md` file with a short
header, which most assistants read.

The assistant needs a shell on a machine where `apograph` is installed and
configured ([getting started](../docs/getting-started.md)). What it reads, names and
paths included, goes to the company behind a cloud model.

## Install

Copy the folder to where your assistant looks for skills, then start a new
session:

| Assistant | Folder | Call it by name |
|---|---|---|
| Claude Code | `~/.claude/skills/` | `/apograph` |
| OpenAI Codex | `~/.agents/skills/` | `$apograph` |
| Grok Build | `~/.grok/skills/` | `/apograph` |
| OpenCode | either of the first two | |

```sh
mkdir -p ~/.claude/skills && cp -r llm/skills/apograph ~/.claude/skills/
```

For one project only, use the same folder inside the project, such as
`.claude/skills/`.

**Claude desktop, claude.ai and ChatGPT** take the folder as a zip
(`cd llm/skills && zip -r apograph.zip apograph`), uploaded in their skills settings.
They can't run a program on your computer from there. In Claude Desktop, use
[`apograph mcp`](../docs/mcp.md) instead: it needs no shell, and changes nothing unless
you allow it in the config.

**A local model** (Ollama, llama.cpp, vLLM, LM Studio) needs a system prompt, the
body of [`SKILL.md`](skills/apograph/SKILL.md) below the second `---`, and a tool:
[`tools.json`](tools.json) defines `run_apograph` in the OpenAI function-calling format.
Your program runs `apograph` with the arguments the model gives, as a list and never
through a shell, and sends back stdout, stderr and the exit code. Refuse `--commit` and
`list add` unless you have just confirmed them: small models follow "ask first" less
reliably than large ones.

## What it asks first

Anything with `--commit`, which is what makes Apograph change files or servers, and
edits of the config or the list. The skill has the assistant show you the dry run and
wait for a yes. `quarantine purge --commit` deletes for good, so it asks separately.
