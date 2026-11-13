---
name: trail-ignore
description: Stop entire-tail tracking a trail for this session. Use when Daniel says "/trail-ignore", "ignore that trail", "stop tracking that trail", "untrack that one", "I don't care about that trail", or when a trail FYI from entire-tail is about a trail this session isn't working on.
argument-hint: "[trail URL | label like k3s-config/10 or P32]  (default: ask which, after listing)"
---

# Trail ignore

entire-tail tracks every trail the transcript names, so trails this session only looked at keep sending FYIs. Ignoring one stops that for this session (it survives a tail restart). It doesn't touch the trail itself.

ARGUMENT (may be empty): $ARGUMENTS

## 1. See what's tracked

```bash
entire-tail trails tracked
```

One line per trail: label, `(this branch)` for the session's own change, title, project trail, URL.

## 2. Ignore

If the argument names a trail, or Daniel did, ignore that one. If an FYI just arrived about a trail that isn't part of this session's work, ignore it without asking: that is what the FYI's hint is for. Never ignore the `(this branch)` trail on your own; only when Daniel asks.

```bash
entire-tail trails ignore <url|label>...
```

Prefer the URL: a label like `web/3` can be ambiguous across projects. Ignoring a project trail (`P32`) drops all its changes.

## 3. Undo

```bash
entire-tail trails ignored
entire-tail trails unignore <url|label>
```

## 4. Reply

One line: what was ignored. When you ignored on your own after an FYI, say so in that line.
