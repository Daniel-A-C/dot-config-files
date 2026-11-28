#!/usr/bin/env bash
# Briefly show the tmux status bar (tabs) and hide it again after a short delay.
# Debounced so rapid tab switching resets the timer without flickering.
# Respects @status_pinned (set to 1 by prefix+g, 0 by prefix+a).

set -u

TMUX_BIN="${TMUX_BIN:-$(command -v tmux 2>/dev/null || echo /opt/homebrew/bin/tmux)}"
DURATION="${1:-$("$TMUX_BIN" show-option -gqv @status_peek_duration 2>/dev/null || true)}"
DURATION="${DURATION:-1.8}"

# If the user explicitly pinned the status bar on (prefix + g), leave it on.
PINNED="$("$TMUX_BIN" show-option -gqv @status_pinned 2>/dev/null || true)"
if [ "$PINNED" = "1" ]; then
  exit 0
fi

# Generate a unique token for this peek invocation to debounce rapid switches.
TOKEN="$$-$(date +%s)"
"$TMUX_BIN" set-option -gq @status_peek_token "$TOKEN"
"$TMUX_BIN" set-option -g status on

sleep "$DURATION"

# Only hide if no newer peek has happened and the user hasn't pinned status on.
CURRENT_TOKEN="$("$TMUX_BIN" show-option -gqv @status_peek_token 2>/dev/null || true)"
PINNED="$("$TMUX_BIN" show-option -gqv @status_pinned 2>/dev/null || true)"
if [ "$CURRENT_TOKEN" = "$TOKEN" ] && [ "$PINNED" != "1" ]; then
  "$TMUX_BIN" set-option -g status off
fi
