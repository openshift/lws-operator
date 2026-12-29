#!/usr/bin/env bash
# OLMv1 lifecycle validation for the Leader Worker Set Operator on a live OpenShift cluster.
# Installs and uninstalls the operator repeatedly through ClusterExtensions. Destructive:
# it removes openshift-lws-operator, the operator's CRDs and every LeaderWorkerSet in the cluster.
# See SKILL.md next to this file.
set -uo pipefail

# ---------------- operator-specific settings ----------------
PKG="leader-worker-set"                          # package in the Red Hat catalog
CE="${CE:-leader-worker-set}"                    # ClusterExtension name
NS="${NS:-openshift-lws-operator}"                     # install namespace
OPDEP="openshift-lws-operator"                      # operator Deployment
OPERAND_KIND="LeaderWorkerSetOperator"        # cluster-scoped operand CR, named "cluster"
OPERAND_RES="leaderworkersetoperators.operator.openshift.io"
OPERAND_CRD="leaderworkersetoperators.operator.openshift.io"          # shipped in the bundle, so OLMv1 owns it
OPERAND_DEP="lws-controller-manager"          # operand (controller) Deployment
WL_KIND="LeaderWorkerSet"
WL_RES="leaderworkersets.leaderworkerset.x-k8s.io"
WL_API="leaderworkerset.x-k8s.io/v1"
WL_CRD="leaderworkersets.leaderworkerset.x-k8s.io"                    # created by the operator, owned by the operand CR
WL_POD_LABEL="leaderworkerset.sigs.k8s.io/name"        # pod label whose value is the workload name
MATCH='/(lws|leaderworkerset|leader-worker-set|disaggregatedset)'                  # cluster-scoped leftovers: matched at the start of the name, so other operators' objects (kueue-leaderworkerset-*) are kept
CHANNEL="${CHANNEL:-stable-v1.1}"      # channel for fresh installs
FROM_CHANNEL="${FROM_CHANNEL:-stable-v1.0}"
UP_FROM="${UP_FROM:-1.0.1}"      # upgrade start
UP_MID="${UP_MID:-1.1.0}"         # optional intermediate hop (empty = none)
UP_TO="${UP_TO:-1.1.1}"            # upgrade target
# -------------------------------------------------------------

CATALOG="${CATALOG:-openshift-redhat-operators}"
IMG="${IMG:-quay.io/openshift/origin-cli:latest}"
SMOKE_NS="${SMOKE_NS:-olmv1-smoke-${PKG}}"
EVIDENCE_DIR="${EVIDENCE_DIR:-./olmv1-evidence-$(date +%Y%m%d-%H%M%S)}"
PHASES=()
INCLUDE_HAZARD=false
ASSUME_YES=false

usage() {
    cat <<EOF
Usage: $0 [--phase P]... [--include-hazard] [--evidence-dir DIR] [--catalog NAME] -y

Phases (default: all, in this order):
  cleanup    remove every trace of $PKG (ClusterExtensions, OLMv0 objects, namespace, CRDs)
  catalog    read channels, versions and install modes for $PKG from catalogd
  install    install, operand, smoke workload, safe uninstall, reinstall, orphan workaround
  negative   watchNamespace rules, unknown config, missing namespace, duplicate extension
  upgrade    $UP_FROM -> ${UP_MID:+$UP_MID -> }$UP_TO, downgrade rules
  migration  OLMv0 Subscription install -> ClusterExtension, keeping running workloads
  all        cleanup catalog install negative upgrade cleanup migration cleanup

--include-hazard  also reproduce the uninstall hazard (deletes every $WL_KIND in the cluster)
-y                required: confirms the cluster may be wiped of $PKG
EOF
}

while (($#)); do
    case $1 in
        --phase) IFS=, read -ra p <<<"$2"; PHASES+=("${p[@]}"); shift 2 ;;
        --include-hazard) INCLUDE_HAZARD=true; shift ;;
        --evidence-dir) EVIDENCE_DIR=$2; shift 2 ;;
        --catalog) CATALOG=$2; shift 2 ;;
        -y|--yes) ASSUME_YES=true; shift ;;
        -h|--help) usage; exit 0 ;;
        *) echo "unknown argument: $1" >&2; usage >&2; exit 2 ;;
    esac
done
((${#PHASES[@]})) || PHASES=(all)
[[ ${PHASES[*]} == all ]] && PHASES=(cleanup catalog install negative upgrade cleanup migration cleanup)

mkdir -p "$EVIDENCE_DIR"
EVIDENCE_DIR=$(cd "$EVIDENCE_DIR" && pwd)
RESULTS="$EVIDENCE_DIR/results.tsv"
exec 2> >(tee -a "$EVIDENCE_DIR/run.log" >&2)

log()  { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
die()  { log "ERROR: $*"; exit 1; }
record() { local id=$1 res=$2; shift 2; printf '%s\t%s\t%s\n' "$id" "$res" "$*" >>"$RESULTS"; log "RESULT $id $res - $*"; }

# ---------------- ClusterExtension helpers ----------------
# ce_apply NAME WATCHNS|- VERSION|- CHANNEL|- [POLICY] [EXTRA_INLINE_LINE]; CRD_SAFETY env sets crdUpgradeSafety
ce_apply() {
    local name=$1 watch=$2 ver=$3 ch=$4 policy=${5:-} extra=${6:-}
    {
        printf 'apiVersion: olm.operatorframework.io/v1\nkind: ClusterExtension\nmetadata:\n  name: %s\nspec:\n  namespace: %s\n' "$name" "$NS"
        if [[ $watch != - || -n $extra ]]; then
            printf '  config:\n    configType: Inline\n    inline:\n'
            [[ $watch != - ]] && printf '      watchNamespace: %s\n' "$watch"
            [[ -n $extra ]] && printf '      %s\n' "$extra"
        fi
        printf '  source:\n    sourceType: Catalog\n    catalog:\n      packageName: %s\n' "$PKG"
        [[ $ver != - ]] && printf '      version: "%s"\n' "$ver"
        [[ $ch != - ]] && printf '      channels:\n        - %s\n' "$ch"
        [[ -n $policy ]] && printf '      upgradeConstraintPolicy: %s\n' "$policy"
        printf '      selector:\n        matchLabels:\n          olm.operatorframework.io/metadata.name: %s\n' "$CATALOG"
        [[ -n ${CRD_SAFETY:-} ]] && printf '  install:\n    preflight:\n      crdUpgradeSafety:\n        enforcement: %s\n' "$CRD_SAFETY"
        true
    } | oc apply -f - >&2
}
ce_cond() { oc get clusterextension "$1" -o jsonpath="{.status.conditions[?(@.type==\"$2\")].status}|{.status.conditions[?(@.type==\"$2\")].reason}|{.status.conditions[?(@.type==\"$2\")].message}" 2>/dev/null; }
ce_msg() { ce_cond "$1" Progressing | cut -d'|' -f2- | cut -c1-400; }
ce_version() { oc get clusterextension "$1" -o jsonpath='{.status.install.bundle.version}' 2>/dev/null; }
# A spec change triggers a reconcile; this skips the controller's error backoff.
ce_kick() { oc annotate clusterextension "$1" olmv1-validate/kick="$(date +%s%N)" --overwrite >/dev/null 2>&1; }
ce_wait_installed() { oc wait clusterextension "$1" --for=condition=Installed --timeout="${2:-300s}" >/dev/null 2>&1; }
ce_wait_version() { # NAME VERSION: installed at VERSION and Progressing=Succeeded
    local i
    for i in $(seq 1 60); do
        [[ $(ce_version "$1") == "$2" && $(ce_cond "$1" Progressing | cut -d'|' -f2) == Succeeded ]] && return 0
        sleep 5
    done
    return 1
}
# Rejections show on Progressing: Retrying (transient) or InvalidConfiguration (terminal).
ce_wait_rejected() {
    local i
    for i in $(seq 1 30); do
        [[ $(ce_cond "$1" Progressing | cut -d'|' -f2) =~ ^(Retrying|InvalidConfiguration|Blocked)$ ]] && return 0
        sleep 3
    done
    return 1
}
ce_delete() { oc delete clusterextension "$1" --ignore-not-found --wait --timeout=300s >&2; }

dep_available() { # NS NAME [SECONDS]
    timeout "${3:-300}s" bash -c "until oc get deployment $2 -n $1 -o jsonpath='{.status.conditions[?(@.type==\"Available\")].status}' 2>/dev/null | grep -q True; do sleep 5; done"
}
ensure_ns() { oc get ns "$1" >/dev/null 2>&1 || oc create ns "$1" >&2; }
leftovers() {
    local o
    o=$( { oc get crd -o name; oc get validatingwebhookconfiguration,mutatingwebhookconfiguration,clusterrole,clusterrolebinding -o name; } 2>/dev/null \
        | grep -E -i "$MATCH" | sed 's#.*/##' | sort | tr '\n' ' ')
    echo "${o:-none}"
}

# Watch-namespace config the installs use: none if the bundle supports AllNamespaces.
WATCH="$NS"
install_modes_file() { echo "$EVIDENCE_DIR/catalog/install-modes.txt"; }
supports() { grep -qx "$1" "$(install_modes_file)" 2>/dev/null; }
set_watch() { if supports AllNamespaces; then WATCH=-; else WATCH=$NS; fi; }

# ---------------- operand and workloads ----------------
operand_up() {
    printf 'apiVersion: operator.openshift.io/v1\nkind: %s\nmetadata:\n  name: cluster\nspec:\n  managementState: Managed\n' "$OPERAND_KIND" | oc apply -f - >&2
    dep_available "$NS" "$OPERAND_DEP" 300
}
operand_down() {
    oc delete "$OPERAND_RES" cluster --ignore-not-found --wait --timeout=120s >&2 \
        || { oc patch "$OPERAND_RES" cluster --type=merge -p '{"metadata":{"finalizers":null}}' >&2; oc delete "$OPERAND_RES" cluster --ignore-not-found --wait=false >&2; }
}
# CRDs the operator created and the operand CR owns. Deleting the CR garbage-collects them,
# and with them every workload of that kind in the cluster.
owned_crds() { oc get crd -o json | jq -r --arg k "$OPERAND_KIND" '.items[]|select(any(.metadata.ownerReferences[]?; .kind==$k))|.metadata.name'; }
orphan_owned_crds() {
    local c
    for c in $(owned_crds); do
        oc patch crd "$c" --type=json -p '[{"op":"remove","path":"/metadata/ownerReferences"}]' >&2
    done
}

container() {
    cat <<EOF
- name: c
  image: $IMG
  command: ["sh", "-c", "$1"]
  resources:
    requests: {cpu: 10m, memory: 32Mi}
  securityContext:
    allowPrivilegeEscalation: false
    runAsNonRoot: true
    capabilities: {drop: ["ALL"]}
    seccompProfile: {type: RuntimeDefault}
EOF
}
indent() { sed "s/^/$(printf '%*s' "$1" '')/"; }
# workload_manifest NAME SECONDS: two pods sleeping SECONDS
workload_manifest() {
    cat <<EOF
apiVersion: leaderworkerset.x-k8s.io/v1
kind: LeaderWorkerSet
metadata:
  name: $1
  namespace: $SMOKE_NS
spec:
  replicas: 1
  leaderWorkerTemplate:
    size: 2
    workerTemplate:
      spec:
        containers:
$(container "sleep $2" | indent 8)
EOF
}
# The webhook can be briefly unavailable while the operand rolls out, so retry.
workload_create() {
    ensure_ns "$SMOKE_NS"
    local m i; m=$(workload_manifest "$@")
    for i in $(seq 1 24); do
        oc apply -f - <<<"$m" >&2 && return 0
        sleep 5
    done
    return 1
}
# Wait for 2 running pods of workload NAME and print their UIDs.
workload_running() {
    timeout 300s bash -c "until [[ \$(oc get pods -n $SMOKE_NS -l $WL_POD_LABEL=$1 --field-selector=status.phase=Running -o name 2>/dev/null | wc -l) -ge 2 ]]; do sleep 5; done" || return 1
    workload_uids "$1"
}
workload_uids() { oc get pods -n "$SMOKE_NS" -l "$WL_POD_LABEL=$1" -o jsonpath='{range .items[*]}{.metadata.uid}{"\n"}{end}' 2>/dev/null | sort | tr '\n' ' '; }
workload_delete() { oc delete "$WL_RES" --all -n "$SMOKE_NS" --ignore-not-found --wait --timeout=120s >/dev/null 2>&1 || true; }
same_pods() { [[ -n $1 && $1 == "$2" ]] && echo "unchanged" || echo "CHANGED (${1:-none} -> ${2:-none})"; }

install_fresh() { # CE at the head of CHANNEL, operator Available
    ensure_ns "$NS"
    ce_apply "$CE" "$WATCH" - "$CHANNEL"
    ce_wait_installed "$CE" 300s && dep_available "$NS" "$OPDEP" 300
}

# ---------------- phases ----------------
phase_cleanup() {
    log "== cleanup"
    oc get ns "$SMOKE_NS" >/dev/null 2>&1 && workload_delete
    oc get crd "$OPERAND_CRD" >/dev/null 2>&1 && operand_down
    local c o
    for c in $(oc get clusterextension -o json | jq -r --arg p "$PKG" '.items[]|select(.spec.source.catalog.packageName==$p)|.metadata.name'); do ce_delete "$c"; done
    oc delete subscription,clusterserviceversion,operatorgroup --all -n "$NS" --ignore-not-found --wait --timeout=120s >/dev/null 2>&1 || true
    oc delete ns "$NS" "$SMOKE_NS" --ignore-not-found --wait --timeout=300s >&2
    for o in $( { oc get validatingwebhookconfiguration,mutatingwebhookconfiguration,clusterrole,clusterrolebinding -o name; } 2>/dev/null | grep -E -i "$MATCH"); do
        oc delete "$o" --ignore-not-found >&2
    done
    for c in $(oc get crd -o name | grep -E -i "$MATCH" | sed 's#.*/##'); do oc delete crd "$c" --ignore-not-found --wait --timeout=120s >&2; done
    log "leftovers after cleanup: $(leftovers)"
}

phase_catalog() {
    local out="$EVIDENCE_DIR/catalog" port=$((20000 + RANDOM % 20000)) pf i ok=false
    mkdir -p "$out"
    oc port-forward -n openshift-catalogd svc/catalogd-service ${port}:443 >/dev/null 2>&1 &
    pf=$!
    for i in $(seq 1 10); do
        sleep 2
        curl -skf "https://localhost:${port}/catalogs/${CATALOG}/api/v1/all" -o "$out/all.jsonl" && { ok=true; break; }
    done
    if ! $ok; then
        kill $pf 2>/dev/null; die "could not read catalog ${CATALOG} through catalogd"
    fi
    kill $pf 2>/dev/null
    jq -c --arg p "$PKG" 'select(.schema=="olm.channel" and .package==$p)|{name,entries}' "$out/all.jsonl" >"$out/channels.jsonl"
    jq -r --arg p "$PKG" 'select(.schema=="olm.bundle" and .package==$p)|.properties[]|select(.type=="olm.package")|.value.version' "$out/all.jsonl" | sort -V >"$out/versions.txt"
    jq -r --arg p "$PKG" --arg v "$UP_TO" 'select(.schema=="olm.bundle" and .package==$p and any(.properties[]; .type=="olm.package" and .value.version==$v))|.properties[]|select(.type=="olm.csv.metadata")|.value.installModes[]|select(.supported)|.type' "$out/all.jsonl" >"$out/install-modes.txt"
    rm -f "$out/all.jsonl"
    [[ -s $out/versions.txt ]] || die "package $PKG not found in $CATALOG"
    set_watch
    record CAT-01 INFO "versions: $(tr '\n' ' ' <"$out/versions.txt"); channels: $(jq -r .name "$out/channels.jsonl" | tr '\n' ' '); $UP_TO install modes: $(tr '\n' ' ' <"$out/install-modes.txt")"
}

phase_install() {
    log "== install"
    local t0 uids after
    t0=$(date +%s)
    if install_fresh; then
        record I01 PASS "ns=$NS watchNamespace=${WATCH/#-/<none>} channel=$CHANNEL -> $(ce_version "$CE") Installed, $OPDEP Available ($(( $(date +%s) - t0 ))s)"
    else
        record I01 FAIL "$(ce_msg "$CE")"; return
    fi
    if operand_up; then record I02 PASS "$OPERAND_KIND/cluster -> $OPERAND_DEP Available; owned CRDs: $(owned_crds | tr '\n' ' ')"
    else record I02 FAIL "$OPERAND_DEP not Available"; return; fi
    workload_create smoke 3600
    if uids=$(workload_running smoke); then record I03 PASS "$WL_KIND runs 2 pods"; else record I03 FAIL "$WL_KIND pods not running: $(oc get pods -n "$SMOKE_NS" --no-headers 2>&1 | head -3 | tr '\n' ';')"; fi
    workload_delete
    record I04 INFO "bundle=$(oc get clusterextension "$CE" -o jsonpath='{.status.install.bundle.name}') Installed=$(ce_cond "$CE" Installed | cut -d'|' -f1,2) Progressing=$(ce_cond "$CE" Progressing | cut -d'|' -f1,2)"

    # I05: safe uninstall with no workloads: operand CR, then ClusterExtension
    operand_down
    ce_delete "$CE"
    if timeout 120s bash -c "while oc get deploy $OPDEP -n $NS >/dev/null 2>&1; do sleep 3; done"; then
        record I05 PASS "operator removed; namespace $(oc get ns "$NS" -o jsonpath='{.status.phase}' 2>/dev/null || echo gone); leftovers: $(leftovers)"
    else
        record I05 FAIL "operator Deployment still present 120s after the ClusterExtension was deleted"
    fi
    if install_fresh && operand_up; then record I06 PASS "reinstall after uninstall: $(ce_version "$CE"), operand Available"
    else record I06 FAIL "reinstall: $(ce_msg "$CE")"; return; fi

    # I07: uninstall while workloads run, orphaning the operator-created CRDs first
    workload_create keep 3600
    uids=$(workload_running keep)
    orphan_owned_crds
    ce_delete "$CE"
    sleep 45
    local crd_ok=no; oc get crd "$WL_CRD" >/dev/null 2>&1 && crd_ok=yes
    after=$(workload_uids keep)
    ensure_ns "$NS"
    if install_fresh && operand_up; then
        local owner cr
        owner=$(oc get crd "$WL_CRD" -o jsonpath='{.metadata.ownerReferences[0].uid}' 2>/dev/null)
        cr=$(oc get "$OPERAND_RES" cluster -o jsonpath='{.metadata.uid}')
        local final; final=$(workload_uids keep)
        if [[ $crd_ok == yes && $(same_pods "$uids" "$final") == unchanged ]]; then
            record I07 PASS "orphaned CRDs before deleting the ClusterExtension: $WL_CRD kept, pods $(same_pods "$uids" "$after") during the gap and $(same_pods "$uids" "$final") after reinstall; CRD re-owned by the new CR: $([[ $owner == "$cr" ]] && echo yes || echo no)"
        else
            record I07 FAIL "orphan workaround: $WL_CRD kept=$crd_ok; pods $(same_pods "$uids" "$final")"
        fi
    else
        record I07 FAIL "reinstall after orphaned uninstall: $(ce_msg "$CE")"
    fi

    if $INCLUDE_HAZARD; then
        # I08: the hazard: ClusterExtension deleted while workloads run, nothing orphaned
        uids=$(workload_running keep)
        ce_delete "$CE"
        sleep 45
        if oc get crd "$WL_CRD" >/dev/null 2>&1; then
            record I08 PASS "hazard did not reproduce: $WL_CRD survived; pods $(same_pods "$uids" "$(workload_uids keep)")"
        else
            record I08 FAIL "HAZARD: deleting the ClusterExtension deleted $OPERAND_CRD -> $OPERAND_KIND/cluster -> $WL_CRD; every $WL_KIND in the cluster is gone (running pods now: $(workload_uids keep | wc -w))"
        fi
        ensure_ns "$NS"
        if install_fresh && operand_up; then record I09 PASS "reinstall after the hazard: no collisions; $OPERAND_KIND/cluster had to be re-created"
        else record I09 FAIL "reinstall after the hazard: $(ce_msg "$CE")"; fi
    fi
    workload_delete
}

phase_negative() {
    log "== negative"
    ensure_ns "$NS"; ensure_ns "$SMOKE_NS"
    # N01: no watchNamespace
    ce_apply "$CE" - - "$CHANNEL"
    if supports AllNamespaces; then
        if ce_wait_installed "$CE" 180s; then record N01 PASS "no watchNamespace: installed in AllNamespaces mode"
        else record N01 FAIL "bundle supports AllNamespaces but install without watchNamespace failed: $(ce_msg "$CE")"; fi
    elif ce_wait_rejected "$CE"; then record N01 PASS "no watchNamespace rejected (no AllNamespaces mode): $(ce_msg "$CE")"
    else record N01 FAIL "no watchNamespace: neither installed nor rejected: $(ce_msg "$CE")"; fi
    ce_delete "$CE"
    # N02: watchNamespace different from the install namespace
    ce_apply "$CE" "$SMOKE_NS" - "$CHANNEL"
    if supports SingleNamespace; then
        if ce_wait_installed "$CE" 180s; then record N02 PASS "watchNamespace=$SMOKE_NS accepted (bundle supports SingleNamespace)"
        else record N02 FAIL "SingleNamespace advertised but rejected: $(ce_msg "$CE")"; fi
    elif ce_wait_rejected "$CE"; then record N02 PASS "watchNamespace=$SMOKE_NS rejected (no SingleNamespace mode): $(ce_msg "$CE")"
    else record N02 FAIL "watchNamespace=$SMOKE_NS neither installed nor rejected"; fi
    ce_delete "$CE"
    # N03: unknown inline config key
    ce_apply "$CE" "$WATCH" - "$CHANNEL" "" "bogusKey: x"
    if ce_wait_rejected "$CE"; then record N03 PASS "unknown config key rejected: $(ce_msg "$CE")"
    else record N03 FAIL "unknown config key not rejected"; fi
    ce_delete "$CE"
    # N04: spec.namespace that does not exist yet
    oc delete ns "$NS" --ignore-not-found --wait --timeout=300s >&2
    ce_apply "$CE" "$WATCH" - "$CHANNEL"
    if ce_wait_rejected "$CE"; then
        local msg; msg=$(ce_msg "$CE")
        sleep 60
        oc create ns "$NS" >&2
        if ce_wait_installed "$CE" 180s; then
            record N04 PASS "missing namespace reported ($msg); installed on its own within 180s of creating it"
        else
            ce_kick "$CE"
            if ce_wait_installed "$CE" 180s; then record N04 PASS "missing namespace reported ($msg); retried only after a spec change (controller backoff)"
            else record N04 FAIL "no recovery after creating the namespace: $(ce_msg "$CE")"; fi
        fi
    else
        record N04 FAIL "missing namespace not reported: $(ce_msg "$CE")"
    fi
    ce_delete "$CE"
    # N05: second ClusterExtension for the same package
    install_fresh >/dev/null 2>&1
    ce_apply "$CE-dup" "$WATCH" - "$CHANNEL"
    if ce_wait_rejected "$CE-dup"; then record N05 PASS "second ClusterExtension rejected: $(ce_msg "$CE-dup")"
    else record N05 FAIL "second ClusterExtension: $(ce_cond "$CE-dup" Installed)"; fi
    ce_delete "$CE-dup"
    ce_delete "$CE"
}

phase_upgrade() {
    log "== upgrade"
    local uids prev down
    ensure_ns "$NS"
    ce_apply "$CE" "$WATCH" "$UP_FROM" "$FROM_CHANNEL"
    if ce_wait_installed "$CE" 300s && dep_available "$NS" "$OPDEP" 300 && operand_up; then
        workload_create keep 3600
        uids=$(workload_running keep)
        record U01 PASS "installed $(ce_version "$CE") from $FROM_CHANNEL, operand and a running $WL_KIND"
    else
        record U01 FAIL "install $UP_FROM: $(ce_msg "$CE")"; return
    fi
    if [[ -n $UP_MID ]]; then
        ce_apply "$CE" "$WATCH" "$UP_TO" "$CHANNEL"
        if ce_wait_rejected "$CE"; then record U02 PASS "$UP_FROM -> $UP_TO (no direct edge) rejected: $(ce_msg "$CE")"
        else record U02 FAIL "$UP_FROM -> $UP_TO not rejected (version $(ce_version "$CE"))"; fi
        ce_apply "$CE" "$WATCH" "$UP_MID" "$CHANNEL"
        sleep 20
        if [[ $(ce_cond "$CE" Progressing) == *"validating upgrade for CRD"* ]]; then
            record U03a FAIL "$UP_FROM -> $UP_MID blocked by the default (Strict) CRD upgrade safety check: $(ce_msg "$CE")"
            CRD_SAFETY=None ce_apply "$CE" "$WATCH" "$UP_MID" "$CHANNEL"
        else
            record U03a PASS "$UP_FROM -> $UP_MID passes the default CRD upgrade safety check"
        fi
        if ce_wait_version "$CE" "$UP_MID" && dep_available "$NS" "$OPERAND_DEP" 300; then
            record U03 PASS "$UP_FROM -> $UP_MID; crdUpgradeSafety=$(oc get clusterextension "$CE" -o jsonpath='{.spec.install.preflight.crdUpgradeSafety.enforcement}'); pods $(same_pods "$uids" "$(workload_uids keep)")"
        else
            record U03 FAIL "$UP_FROM -> $UP_MID: $(ce_msg "$CE")"; return
        fi
    fi
    prev=$(ce_version "$CE")
    ce_apply "$CE" "$WATCH" "$UP_TO" "$CHANNEL"
    sleep 20
    if [[ $(ce_cond "$CE" Progressing) == *"validating upgrade for CRD"* ]]; then
        record U04a FAIL "$prev -> $UP_TO blocked by the default (Strict) CRD upgrade safety check: $(ce_msg "$CE")"
        CRD_SAFETY=None ce_apply "$CE" "$WATCH" "$UP_TO" "$CHANNEL"
    fi
    if ce_wait_version "$CE" "$UP_TO" && dep_available "$NS" "$OPDEP" 300 && dep_available "$NS" "$OPERAND_DEP" 300; then
        record U04 PASS "$prev -> $UP_TO; pods $(same_pods "$uids" "$(workload_uids keep)")"
    else
        record U04 FAIL "$prev -> $UP_TO: $(ce_msg "$CE")"
    fi
    workload_create after-upgrade 3600
    if workload_running after-upgrade >/dev/null; then record U05 PASS "new $WL_KIND runs after the upgrade"
    else record U05 FAIL "new $WL_KIND after the upgrade did not start"; fi
    down=${UP_MID:-$UP_FROM}
    ce_apply "$CE" "$WATCH" "$down" "$CHANNEL"
    if ce_wait_rejected "$CE"; then record U06 PASS "downgrade $UP_TO -> $down rejected under CatalogProvided"
    else record U06 FAIL "downgrade not rejected (version $(ce_version "$CE"))"; fi
    ce_apply "$CE" "$WATCH" "$down" "$CHANNEL" SelfCertified
    if ce_wait_version "$CE" "$down"; then record U07 INFO "downgrade $UP_TO -> $down with SelfCertified: accepted; operand Available: $(dep_available "$NS" "$OPERAND_DEP" 180 && echo yes || echo no)"
    else record U07 INFO "downgrade $UP_TO -> $down with SelfCertified: not completed: $(ce_msg "$CE")"; fi
    workload_delete
}

phase_migration() {
    log "== migration"
    local csv ver ch uids after
    # M01: OLMv0 install, operand, running workload
    cat <<EOF | oc apply -f - >&2
apiVersion: v1
kind: Namespace
metadata:
  name: $NS
---
apiVersion: operators.coreos.com/v1
kind: OperatorGroup
metadata:
  name: $PKG
  namespace: $NS
spec:
  targetNamespaces: [$NS]
---
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: $PKG
  namespace: $NS
spec:
  channel: $FROM_CHANNEL
  name: $PKG
  source: ${OLMV0_SOURCE:-redhat-operators}
  sourceNamespace: openshift-marketplace
EOF
    if ! timeout 400s bash -c "until c=\$(oc get subscription $PKG -n $NS -o jsonpath='{.status.installedCSV}' 2>/dev/null); [[ -n \$c && \$(oc get csv \$c -n $NS -o jsonpath='{.status.phase}' 2>/dev/null) == Succeeded ]]; do sleep 10; done"; then
        record M01 FAIL "OLMv0 CSV did not reach Succeeded"; return
    fi
    csv=$(oc get subscription "$PKG" -n "$NS" -o jsonpath='{.status.installedCSV}')
    ver=$(oc get csv "$csv" -n "$NS" -o jsonpath='{.spec.version}')
    ch=$(oc get subscription "$PKG" -n "$NS" -o jsonpath='{.spec.channel}')
    dep_available "$NS" "$OPDEP" 300 && operand_up
    workload_create keep 3600
    uids=$(workload_running keep)
    record M01 PASS "OLMv0 install $csv, operand and a running $WL_KIND"

    # M02: remove OLMv0 objects and create a ClusterExtension for the same version
    oc delete subscription "$PKG" -n "$NS" >&2
    oc delete csv "$csv" -n "$NS" --wait --timeout=120s >&2
    oc delete operatorgroup --all -n "$NS" >&2
    ce_apply "$CE" "$WATCH" "$ver" "$ch"
    if ce_wait_installed "$CE" 180s; then
        record M02 PASS "ClusterExtension adopted the OLMv0 objects: $(ce_version "$CE")"
    else
        oc get clusterobjectset -o json >"$EVIDENCE_DIR/clusterobjectsets.json" 2>/dev/null
        jq -r --arg ce "$CE" '.items[]|select(.metadata.name|startswith($ce))|.status.observedPhases[]?.objectDetails[]?|select(any(.messages[]?; test("collision")))|"\(.resource) \(.namespace // "-") \(.name)"' \
            "$EVIDENCE_DIR/clusterobjectsets.json" | sort -u >"$EVIDENCE_DIR/migration-collisions.txt"
        record M02 FAIL "ClusterExtension does not adopt OLMv0 leftovers; colliding: $(awk '{print $3}' "$EVIDENCE_DIR/migration-collisions.txt" | tr '\n' ' ')"

        # M03: documented procedure: orphan owned CRDs, back up and remove the operand CR,
        # delete the colliding objects, let the install finish, restore the CR.
        orphan_owned_crds
        oc get "$OPERAND_RES" cluster -o json | jq 'del(.metadata.uid,.metadata.resourceVersion,.metadata.creationTimestamp,.metadata.generation,.metadata.managedFields,.status)' >"$EVIDENCE_DIR/operand-cr-backup.json"
        operand_down
        local r rns n
        while read -r r rns n; do
            [[ -z $r ]] && continue
            if [[ $rns == - ]]; then oc delete "$r" "$n" --ignore-not-found --wait --timeout=120s >&2
            else oc delete "$r" "$n" -n "$rns" --ignore-not-found >&2; fi
        done <"$EVIDENCE_DIR/migration-collisions.txt"
        ce_kick "$CE"
        if ce_wait_installed "$CE" 300s && dep_available "$NS" "$OPDEP" 300; then
            oc apply -f "$EVIDENCE_DIR/operand-cr-backup.json" >&2
            dep_available "$NS" "$OPERAND_DEP" 300
            after=$(workload_uids keep)
            if [[ $(same_pods "$uids" "$after") == unchanged ]]; then
                record M03 PASS "migrated to $(ce_version "$CE") with the documented procedure; running $WL_KIND pods unchanged"
            else
                record M03 FAIL "migrated to $(ce_version "$CE") but workloads were lost: pods $(same_pods "$uids" "$after")"
            fi
        else
            record M03 FAIL "not installed after removing the colliding objects: $(ce_msg "$CE")"
        fi
    fi
    workload_create after-migration 3600
    if workload_running after-migration >/dev/null; then record M04 PASS "new $WL_KIND runs on the migrated install"
    else record M04 FAIL "new $WL_KIND after migration did not start"; fi
    workload_delete
}

write_report() {
    local f="$EVIDENCE_DIR/report.md"
    {
        echo "# OLMv1 validation: $PKG"
        echo
        echo "Cluster: $(oc get clusterversion version -o jsonpath='{.status.desired.version}' 2>/dev/null), catalog $CATALOG, $(date -u +%Y-%m-%dT%H:%MZ)."
        echo
        printf 'PASS %s, FAIL %s, INFO %s\n\n' "$(grep -c $'\tPASS\t' "$RESULTS")" "$(grep -c $'\tFAIL\t' "$RESULTS")" "$(grep -c $'\tINFO\t' "$RESULTS")"
        echo "| ID | Result | Detail |"
        echo "|---|---|---|"
        awk -F'\t' '{gsub(/\|/,"/",$3); print "| "$1" | "$2" | "$3" |"}' "$RESULTS"
    } >"$f"
    log "report: $f"
}

main() {
    command -v oc >/dev/null && command -v jq >/dev/null && command -v curl >/dev/null || die "oc, jq and curl are required"
    oc whoami --request-timeout=15s >/dev/null 2>&1 || die "not logged in to a cluster"
    oc api-resources --api-group=olm.operatorframework.io -o name 2>/dev/null | grep -q '^clusterextensions' || die "ClusterExtension API not served (OLMv1 missing)"
    oc get crd certificates.cert-manager.io >/dev/null 2>&1 || log "WARNING: cert-manager not installed; the operand may never become Available"
    $ASSUME_YES || die "this removes $PKG, its CRDs and every $WL_KIND from $(oc whoami --show-server); rerun with -y"
    [[ -s $(install_modes_file) ]] || [[ " ${PHASES[*]} " == *" catalog "* ]] || phase_catalog
    set_watch
    local ph
    for ph in "${PHASES[@]}"; do
        declare -F "phase_$ph" >/dev/null || die "unknown phase $ph"
        "phase_$ph"
    done
    write_report
}
main
