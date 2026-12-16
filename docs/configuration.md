# Configuration

Settings live in `~/.selfship/sship-oss/config.yml`. Most can also be changed in the local UI at `http://127.0.0.1:45117/settings`. API keys are never stored in `config.yml`: each goes in its own key file with mode `0600`.

## Evaluation runtime

Selfship's own model calls use the agent runtime you choose during `selfship init`, or later under Settings. That choice is stored under `evaluation:` in `config.yml`.

- Ready runtimes are prompted through the Agent Client Protocol when their command speaks it, and the model you pick is applied after the session opens.
- Claude Code and Codex use their own commands when an ACP adapter is not installed.
- Otherwise you set an OpenAI-compatible base URL and model. The API key goes in `~/.selfship/sship-oss/evaluation_api_key`, not in the yaml. Selfship does not read `OPENAI_API_KEY`.

Chats are recorded whether or not a runtime is chosen.

## Step labels

By default, Selfship labels each step of a session with word lists (see [Skills](skills.md#what-selfship-reads)). To have a model label steps instead, open Settings, choose **Jev (LLM)** under **Step labels**, pick a **Provider** (**TypeSafe** or **OpenRouter**) and **Model**, and paste that provider's API key. Selfship checks the key when you save, stores it in its own mode-`0600` key file, and uses Jev from the next discovery pass.

For each step, Selfship sends what you and the agent said in that session up to your next message, without tool calls and with common secret formats removed. A step whose call fails falls back to the word lists.

## Decision providers

Structured decision calls (step labels and decision experiments) use a pluggable provider layer (`pkg/inference`). Each provider exposes a static list of supported models.

| Provider (`labels.provider`) | Endpoint | Supported models (`labels.model`) | Key file (mode `0600`) | Env variable |
|---|---|---|---|---|
| `typesafe` (default) | `https://api.typesafe.ai/v1/systemone` | `jev-1.14.0` (Jev 1.14) | `~/.selfship/sship-oss/typesafe_key` | `TYPESAFE_API_KEY` |
| `openrouter` | `https://openrouter.ai/api/alpha/decisions` | `typesafe/jev-1.14` (Jev 1.14) | `~/.selfship/sship-oss/openrouter_key` | `OPENROUTER_API_KEY` |

Configure under Settings → **Evaluation** → **Step labels**, or in `config.yml`:

```yaml
labels:
  classifier: llm            # words | llm
  provider: openrouter       # typesafe | openrouter
  model: typesafe/jev-1.14   # optional; defaults to the provider's first model
```

## People

Sessions can come from several people, and one person may work under more than one email or account. The `people:` list says which identities belong to one person, so the [Behaviour](behaviour.md#one-person-at-a-time) page can learn each person separately:

```yaml
people:
  - name: Ana
    emails: [ana@work.example, ana@side.example]   # case does not matter
    account_ids: [user_01ABC]                       # matched against a session's account id
    unknown: true                                   # also claims sessions with no email or account id
```

- A session goes to the person who lists its email, otherwise its account id. A session no one lists counts as its own person, named by its email or account id.
- At most one person can set `unknown: true`. Use it for yourself on your own machine: local Cursor, Hermes, Codex, and Goose sessions usually carry no identity. It also claims sessions posted through cloud ingest without one.
- An email or account id can belong to one person only. Selfship refuses a list that breaks this and logs why, then treats every identity as its own person until the file is fixed.
- Edit the file by hand. Settings saves and `selfship init` keep the section. A change applies from the next behaviour pass.

## Environment overrides

Environment variables override `config.yml` and key files (useful under `selfship dev` or hosted deployments):

- `DIRECTION_CLASSIFIER=llm` (or `words`)
- `DIRECTION_PROVIDER=openrouter` (or `typesafe`)
- `OPENROUTER_API_KEY` / `TYPESAFE_API_KEY`
- `SELFSHIP_TOKEN`: require this secret on both local ports (see [Using Selfship](usage.md#ports-and-access))

## Updates

See [Updates](updates.md) for the `update:` block.
