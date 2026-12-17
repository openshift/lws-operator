# Patches

Downstream carry patches applied on top of the `kubernetes-sigs/lws` submodule
(`upstream/lws/src`) by `upstream/lws/build.sh` before building the operand.

There are currently no patches: the operand is built from upstream unmodified.
Prefer fixing things upstream. If a carry is unavoidable, add a `NNN-description.patch`
file here (generated with `git -C upstream/lws/src diff > upstream/lws/patch/NNN-description.patch`)
and document below what it does and the upstream PR that will let us drop it.
