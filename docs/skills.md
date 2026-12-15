# Skills

The Skills page at `http://127.0.0.1:45117/skills` lists jobs Selfship saw you do with your agents in at least three sessions, written up as skills you can edit, accept, or ignore. Selfship looks every 6 hours, or when you press **Analyse Now** (`selfship analyse` does the same). It uses the runtime chosen in Settings (see [Configuration](configuration.md)).

## What Selfship reads

Selfship reads what you asked, what the agent answered, and what the agent did: the commands it ran, the files it read and edited, and the calls that failed.

Your next message decides how each step went. "No", "wait", or "still broken" marks it corrected. "Perfect", "works", "ship it", or "commit and push" marks it a success. Anything else is neutral. To have a model label steps instead of word lists, see [Step labels](configuration.md#step-labels).

## What a skill contains

Each proposed skill has these parts:

- **Steps** that name the commands and files the sessions used.
- **Verification**: how to check the job worked. A proposal without one is not shown.
- **Failure modes**: mistakes you corrected in those sessions, each with the fix that followed.

## How skills are checked

Before a new or changed skill is shown, Selfship checks it against the sessions it came from. Steps, commands, or failure modes those sessions do not show are removed, and so is a skill those sessions do not support. Each card shows:

- **Why this was proposed**: what repeats across the sessions.
- How many steps in those sessions succeeded and how many you corrected.
- What the check found. "Checked against its sessions" means the skill passed as written. "Corrected after checking against its sessions" means parts the sessions did not support were removed.

Skills you accept, ignore, or edit are never changed by later passes.
