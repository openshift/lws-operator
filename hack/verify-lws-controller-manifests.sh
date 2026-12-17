#!/usr/bin/env bash
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

set -o errexit
set -o nounset
set -o pipefail

SCRIPT_ROOT="$(realpath "$(dirname "$(readlink -f "$0")")"/..)"

pushd "${SCRIPT_ROOT}" >/dev/null
git submodule update --init upstream/lws/src
LWS_COMMIT="$(git -C upstream/lws/src rev-parse HEAD)"

"${SCRIPT_ROOT}/hack/update-lws-controller-manifests.sh"

if [ -n "$(git status --porcelain -- bindata/assets/lws-controller-generated/ deploy/)" ];then
    git status --porcelain -- bindata/assets/lws-controller-generated/ deploy/
    echo "assets do not match the kubernetes-sigs/lws submodule at ${LWS_COMMIT}. Please run make generate-controller-manifests" >&2
    exit 2
fi

if [ -n "$(git -C upstream/lws/src status --porcelain)" ];then
    echo "upstream/lws/src was left dirty by manifest generation" >&2
    exit 2
fi
popd >/dev/null
