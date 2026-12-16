# People in config.yml

## What shipped

`config.yml` takes a `people:` list that says which identities belong to one person. Each entry names a person and lists that person's emails and account ids. One entry may also claim every session that carries no identity. Selfship can now turn any session into a person: a listed name, or the session's own email or account id when no entry claims it.

```yaml
people:
  - name: Ana
    emails: [ana@work.example, ana@side.example]
    account_ids: [user_01ABC]
    unknown: true
```

## Why

Sessions now arrive from more than one person. Cloud ingest and Claude Code telemetry put an account id and email on a session, while local Cursor, Hermes, and Codex sessions carry none. The behaviour model should learn one person at a time, and one person often works under several emails. The list says who is who, and it lives in `config.yml` with the other settings. A Settings page for it can come later.

## Impact

- Users: none yet. Nothing groups sessions by person until behaviour analysis reads the list (see Limits).
- Systems: new package `pkg/people`, which the hosted service can import, and `config.LoadPeople`. `selfship init` carries `people:` over when it rewrites `config.yml`. No database change.
- Adjacent features: the Settings, step labels, and evaluation saves already edit the YAML tree in place and leave `people:` alone. That is covered by a test.

## How it works

- `config.LoadPeople(path)` ([internal/config/people.go](../internal/config/people.go)) reads the section. A missing file or section lists nobody.
- `people.New` ([pkg/people/people.go](../pkg/people/people.go)) checks the list. It refuses an entry with no name, a name used twice (case ignored), an email or account id under two people, and two people with `unknown: true`.
- `Directory.Resolve(Identity{Email, HumanID, AccountUUID})` works in this order:
  1. The email, case ignored. A `human_id` that holds an email counts as the email.
  2. `human_id`, then `account_uuid`, against `account_ids`.
  3. With no email and no account id, the person with `unknown: true`.
- A session no entry claims gets the key `email:<email>` or `account:<id>`, so an unlisted person is still kept apart from the others. A listed person's key is `person:<name>`.
- `selfship init` rewrites `config.yml` from scratch. `keptSections` in [internal/init/init.go](../internal/init/init.go) copies `people:` into the new file. When the old file does not parse, init saves it as `config.yml.bak` and writes a fresh one, as it always has.

## How to operate

- Edit `~/.selfship/sship-oss/config.yml` by hand. The emails to use are in the sessions table (`user_email`, `human_id`, `account_uuid`).
- To turn it off, delete the section. Every session is then its own identity.
- `unknown: true` also claims cloud-ingested sessions that arrive with no identity. Set it only when everyone who holds the ingest key is that person.

## Limits and follow-ups

- Nothing reads the list at runtime yet. The next step stores a person on each behaviour turn and builds the behaviour summary and the AutoAlign model per person (plan steps 2–4).
- There is no Settings UI for the list yet.
- A session's identity is read as stored. A Cursor session gets an email only when someone sets `user_email` on it.
