#!/usr/bin/env sh
set -eu
ROOT=$(git rev-parse --show-toplevel)
HOOKS="$ROOT/.git/hooks"
mkdir -p "$HOOKS"
cp "$ROOT/enforcement/git-hooks/pre-commit" "$HOOKS/pre-commit"
cp "$ROOT/enforcement/git-hooks/pre-push" "$HOOKS/pre-push"
chmod +x "$HOOKS/pre-commit" "$HOOKS/pre-push"
echo "AI Native hooks installed. CI remains the authoritative enforcement boundary."
