---
name: metaplay-devops-gameconfig-localization
description: Load before publishing, rolling back, or deleting game configs or localizations with `metaplay gameconfig` / `metaplay localization`.
---

# Game configs and localizations

`metaplay gameconfig` and `metaplay localization` (preview) manage the archives in an environment: `list`, `get`, `download`, `upload`, `publish`, `archive`, `delete`. See `--help` for flags. The active item is the one the server and clients use; `list` marks it with `*`. `get` and `download` default to it.

## Safety

Publishing (`publish`, `upload --publish`) changes what live players get, and `delete` is permanent. Confirm with the user before doing either on production.

## Rollout (game configs)

- `--rollout=next-login` (default): connected players keep the old config until their next login.
- `--rollout=force-reconnect`: disconnects the connected players so they reconnect with the new config. Use only for critical fixes.

## Common tasks

- **Deploy a new config:** `upload ENV FILE --publish`. If the publish fails, the upload is removed. Without `--publish`, it stays unpublished.
- **Roll back:** `list ENV`, then `publish ENV <older-id>`.
- **Clean up:** `archive` hides items from lists and is undone with `--undo`. Prefer it over `delete`.
- **Scripting:** `list`, `get` and `upload` take `--format=json`. `upload` prints `{"id": "<new id>"}`.
