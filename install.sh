#!/usr/bin/env bash
# Install entire-tail.
#
# Builds the Go binary in place, then:
#   1. If the `entire` CLI is on $PATH, registers tail, wtf, and trails plugins.
#   2. Drops entire-tail, entire-wtf, and entire-trails symlinks in ~/.local/bin.
#      Dashboard symlinks select their command from argv[0].
#   3. Links amp-plugin/entire-tail.ts into ~/.config/amp/plugins.
#
# The binary embeds its themes (go:embed), so it is self-contained — the
# symlink works from anywhere and editing themes/ requires a rebuild.

set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
BIN="$HERE/entire-tail"

# ── build ─────────────────────────────────────────────────────────────────────
if ! command -v go >/dev/null 2>&1; then
  echo "error: Go toolchain not found. Install Go (https://go.dev/dl/) and re-run." >&2
  exit 1
fi
VERSION="1.0.0-dev"
if [ -x "$HERE/version.sh" ]; then
  VERSION="$(cd "$HERE" && ./version.sh)"
fi
echo "Building entire-tail $VERSION..."
( cd "$HERE" && go build -ldflags "-X main.version=$VERSION" -o "$BIN" . )
echo "Built: $BIN"

# ── sign with a stable identity (macOS) ──────────────────────────────────────
# Go signs ad-hoc as "a.out", which macOS privacy grants (TCC) pin to the exact
# build: every reinstall loses the serve daemon's iCloud Drive access (the
# threads vault lives there) and the Settings toggle won't stick for it. A
# certificate signature with a fixed identifier gives every build the same
# identity, so one Allow lasts. The certificate is found by team, not name:
# ENTIRE_TAIL_SIGN_TEAM (default ZPXQN3927Y, the iOS app's team), or set
# ENTIRE_TAIL_SIGN_IDENTITY to a codesign identity outright.
sign_identity() {
  if [ -n "${ENTIRE_TAIL_SIGN_IDENTITY:-}" ]; then
    echo "$ENTIRE_TAIL_SIGN_IDENTITY"
    return
  fi
  team="${ENTIRE_TAIL_SIGN_TEAM:-ZPXQN3927Y}"
  security find-identity -v -p codesigning 2>/dev/null |
    sed -nE 's/^ *[0-9]+\) ([0-9A-F]{40}) "Apple Development: .*/\1/p' |
    while read -r sha; do
      if security find-certificate -a -Z -p 2>/dev/null |
         awk -v sha="$sha" '/^SHA-1 hash:/{keep=($3==sha)} keep' |
         openssl x509 -noout -subject 2>/dev/null | grep -q "OU *= *$team"; then
        echo "$sha"
        break
      fi
    done
}
if [ "$(uname)" = Darwin ] && command -v codesign >/dev/null 2>&1; then
  ID="$(sign_identity)"
  if [ -n "$ID" ] && codesign --force --sign "$ID" --identifier io.entire.entire-tail "$BIN" 2>&1; then
    echo "Signed: io.entire.entire-tail"
  else
    echo "note: no Apple Development certificate for team ${ENTIRE_TAIL_SIGN_TEAM:-ZPXQN3927Y}; left ad-hoc signed." >&2
    echo "      macOS privacy grants (iCloud Drive for 'serve') will reset on every reinstall." >&2
  fi
fi

# ── standalone install: symlink into ~/.local/bin ────────────────────────────
LOCAL_BIN="$HOME/.local/bin"
mkdir -p "$LOCAL_BIN"
ln -sf "$BIN" "$LOCAL_BIN/entire-tail"
echo "Linked: $LOCAL_BIN/entire-tail -> $BIN"
ln -sf "$BIN" "$LOCAL_BIN/entire-wtf"
echo "Linked: $LOCAL_BIN/entire-wtf -> $BIN"
ln -sf "$BIN" "$LOCAL_BIN/entire-trails"
echo "Linked: $LOCAL_BIN/entire-trails -> $BIN"

# ── Amp plugin: live feed so Amp tails skip `amp threads export` polling ─────
AMP_PLUGINS="$HOME/.config/amp/plugins"
mkdir -p "$AMP_PLUGINS"
ln -sf "$HERE/amp-plugin/entire-tail.ts" "$AMP_PLUGINS/entire-tail.ts"
echo "Linked: $AMP_PLUGINS/entire-tail.ts (loads in Amp sessions started from now on)"

# ── entire plugin install (best-effort) ──────────────────────────────────────
if command -v entire >/dev/null 2>&1; then
  # --force so a re-install replaces existing entries instead of erroring.
  if entire plugin install "$LOCAL_BIN/entire-tail" --force 2>&1 &&
     entire plugin install "$LOCAL_BIN/entire-wtf" --force 2>&1 &&
     entire plugin install "$LOCAL_BIN/entire-trails" --force 2>&1; then
    echo "Registered as entire plugins: 'entire tail', 'entire wtf', 'entire trails'."
  else
    echo "warn: 'entire plugin install' failed — falling back to the ~/.local/bin symlink." >&2
  fi
else
  echo "note: 'entire' CLI not on \$PATH. Skipping plugin install."
  echo "      You can still run the standalone 'entire-tail' command."
fi

# ── thread-handover skill: one copy for Claude and Amp ───────────────────────
mkdir -p "$HOME/.agents/skills/thread-handover" "$HOME/.claude/skills"
cp "$HERE/docs/skills/thread-handover/SKILL.md" "$HOME/.agents/skills/thread-handover/SKILL.md"
ln -sfn "$HOME/.agents/skills/thread-handover" "$HOME/.claude/skills/thread-handover"
echo "Installed: ~/.agents/skills/thread-handover (linked from ~/.claude/skills/thread-handover)"

# ── /handover command and batch handover skill (vendored copies) ─────────────
# Never write through or replace a symlink: the target is owned elsewhere.
install_copy() {
  src="$1"; dst="$2"
  mkdir -p "$(dirname "$dst")"
  shown="~${dst#$HOME}"
  if [ -L "$dst" ]; then
    echo "skipping $shown: it is a symlink to $(readlink "$dst"); update that file from ${src#$HERE/}"
    return 0
  fi
  cp "$src" "$dst"
  echo "Installed: $shown"
}
install_copy "$HERE/docs/skills/handover-command.md" "$HOME/.claude/commands/handover.md"
install_copy "$HERE/docs/handover-sessions-skill.md" "$HOME/.claude/skills/handover-sessions/SKILL.md"

# ── Amp: "handover" resolves through ~/.config/amp/skills/handover ───────────
install_copy "$HERE/docs/skills/amp-handover-skill.md" "$HOME/.config/amp/skills/handover/SKILL.md"
install_copy "$HERE/docs/skills/thread-handover/SKILL.md" "$HOME/.config/amp/skills/thread-handover/SKILL.md"

# ── threads-bootstrap skill: same layout as thread-handover ──────────────────
install_copy "$HERE/docs/skills/threads-bootstrap/SKILL.md" "$HOME/.agents/skills/threads-bootstrap/SKILL.md"
ln -sfn "$HOME/.agents/skills/threads-bootstrap" "$HOME/.claude/skills/threads-bootstrap"

# ── thread-title skill (/thread-title): same layout ──────────────────────────
install_copy "$HERE/docs/skills/thread-title/SKILL.md" "$HOME/.agents/skills/thread-title/SKILL.md"
ln -sfn "$HOME/.agents/skills/thread-title" "$HOME/.claude/skills/thread-title"

# ── trail-ignore skill (/trail-ignore): same layout ──────────────────────────
install_copy "$HERE/docs/skills/trail-ignore/SKILL.md" "$HOME/.agents/skills/trail-ignore/SKILL.md"
ln -sfn "$HOME/.agents/skills/trail-ignore" "$HOME/.claude/skills/trail-ignore"

# ── thread-link skill (/thread-link): same layout, plus Amp like thread-handover
install_copy "$HERE/docs/skills/thread-link/SKILL.md" "$HOME/.agents/skills/thread-link/SKILL.md"
ln -sfn "$HOME/.agents/skills/thread-link" "$HOME/.claude/skills/thread-link"
install_copy "$HERE/docs/skills/thread-link/SKILL.md" "$HOME/.config/amp/skills/thread-link/SKILL.md"
