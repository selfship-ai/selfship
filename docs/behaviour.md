# Behaviour

The Behaviour page at `http://127.0.0.1:45117/behaviour` shows how and why you steer your coding agents across multi-turn sessions:

- **Key insights** highlighting your top friction driver, how failed tool calls affect distrust, which work types trigger POV or scope adjustments, and your most repeated workflow.
- **Common workflows**: phase paths that are not just a slice of a longer path, two-phase loops such as `Research ↔ Build`, and short sessions whose whole path is two or three phases. The top patterns are shown first, with an option to expand the rest.
- **Decision drivers, steering moves, triggers, and chains** across all post-agent turns.

## When it runs

Behaviour analysis runs automatically after `selfship sync`, after skill discovery passes (`selfship analyse` / **Analyse Now**), and every 6 hours, using the decision provider configured under **Settings → Step labels** (see [Decision providers](configuration.md#decision-providers)). Labels are cached locally by content hash so incremental runs only call the provider for new turns.
