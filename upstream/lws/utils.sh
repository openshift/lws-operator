#!/usr/bin/env bash
# shellcheck disable=SC2164

# Apply downstream carry patches from patch/ to the kubernetes-sigs/lws submodule.
# Patches are idempotent: an already-applied patch is skipped.
apply_patches() {
  shopt -s nullglob
  for patch in patch/*.patch; do
    pushd src >/dev/null
    if git apply --check --reverse ../"$patch" 2>/dev/null; then
      echo "Skipping $patch (already applied)"
    else
      echo "Applying $patch"
      git apply ../"$patch" || {
        echo "Error: Failed to apply $patch — patch may need updating after a submodule sync"
        popd >/dev/null
        return 1
      }
    fi
    popd >/dev/null
  done
  shopt -u nullglob
}
