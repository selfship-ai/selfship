# Behaviour

The Behaviour page at `http://127.0.0.1:45117/behaviour` shows how and why you steer your coding agents across multi-turn sessions:

- **Key insights** highlighting your top friction driver, how failed tool calls affect distrust, which work types trigger POV or scope adjustments, and your most repeated workflow.
- **Common workflows**: phase paths that are not just a slice of a longer path, two-phase loops such as `Research ↔ Build`, and short sessions whose whole path is two or three phases. The top patterns are shown first, with an option to expand the rest.
- **Decision drivers, steering moves, triggers, and chains** across all post-agent turns.

## One person at a time

When sessions come from more than one person, the Behaviour pages show one person at a time. Pick someone from **Person** at the top of the left column, above Overview, Verify, and AutoAlign, or pick **All people** to see everyone together. The person you pick stays picked as you move between the three views. With no choice, the pages show the person who has `unknown: true` in the [`people:` list](configuration.md#people), or everyone when no one has it.

The list holds everyone who has sessions, with their session and decision counts under it. People not in `people:` are shown by the part of their email before the @. Someone whose sessions never go past their first message has no decisions yet. Their Overview says so, Verify has nothing to test, and AutoAlign still shows their live sessions.

- Each person's insights, workflows, drivers, and holdout accuracy come from their sessions only.
- Predictions for a person learn from that person's decisions once they have 40 or more. Before that, they learn from everyone's, and the Verify page says so.
- AutoAlign predicts each live session with the model of the person who ran it, and its accuracy figures cover the person you picked.

## When it runs

Behaviour analysis runs automatically after `selfship sync`, after skill discovery passes (`selfship analyse` / **Analyse Now**), and every 6 hours, using the decision provider configured under **Settings → Step labels** (see [Decision providers](configuration.md#decision-providers)). Labels are cached locally by content hash so incremental runs only call the provider for new turns.
