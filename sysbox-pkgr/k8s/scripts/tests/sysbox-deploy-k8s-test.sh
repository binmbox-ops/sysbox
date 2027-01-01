#!/bin/bash

#
# Copyright 2024 Nestybox, Inc.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     https://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.
#

#
# Unit tests for the containerd-related functions of sysbox-deploy-k8s.sh.
#
# The deploy script only defines its functions when sourced (it runs main()
# when executed directly), so this harness sources it and exercises the
# functions against a fake host layout with stubbed kubectl/systemctl
# binaries. The containerd config tests additionally require dasel on PATH;
# they are skipped without it.
#
# Usage: sysbox-deploy-k8s-test.sh
#

set -o errexit
set -o pipefail
set -o nounset

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
deploy_script="${script_dir}/../sysbox-deploy-k8s.sh"

tmpdir="$(mktemp -d)"
trap 'rm -rf "${tmpdir}"' EXIT

#
# Stubs for kubectl and systemctl, controlled by environment variables.
#
stub_bin="${tmpdir}/bin"
mkdir -p "${stub_bin}"

cat >"${stub_bin}/kubectl" <<'EOF'
#!/bin/sh
# Stub kubectl: prints $KUBECTL_STUB_OUTPUT and exits $KUBECTL_STUB_RC.
printf '%s' "${KUBECTL_STUB_OUTPUT:-}"
exit "${KUBECTL_STUB_RC:-0}"
EOF

cat >"${stub_bin}/systemctl" <<'EOF'
#!/bin/sh
# Stub systemctl: exits $SYSTEMCTL_STUB_RC.
exit "${SYSTEMCTL_STUB_RC:-0}"
EOF

chmod +x "${stub_bin}/kubectl" "${stub_bin}/systemctl"
export PATH="${stub_bin}:${PATH}"

#
# Fake host layout.
#
host_root="${tmpdir}/host"
mkdir -p "${host_root}/etc" "${host_root}/var/lib"
printf 'ID=ubuntu\nVERSION_ID="22.04"\n' >"${host_root}/os-release"

export SYSBOX_VERSION="0.7.4-0"
export NODE_NAME="test-node"

# shellcheck source=/dev/null
source "${deploy_script}"

# Point the script's host mounts at the fake host layout.
host_etc="${host_root}/etc"
host_var_lib="${host_root}/var/lib"
host_os_release="${host_root}/os-release"
host_containerd_conf_file=""
host_containerd_conf_file_backup=""

pass=0
fail=0
skip=0

assert_eq() {
	local name="$1" got="$2" want="$3"
	if [ "${got}" == "${want}" ]; then
		echo "PASS: ${name}"
		pass=$((pass + 1))
	else
		echo "FAIL: ${name}: got '${got}', want '${want}'"
		fail=$((fail + 1))
	fi
}

assert_rc() {
	local name="$1" rc="$2" want="$3"
	if [ "${rc}" == "${want}" ]; then
		echo "PASS: ${name}"
		pass=$((pass + 1))
	else
		echo "FAIL: ${name}: rc=${rc}, want ${want}"
		fail=$((fail + 1))
	fi
}

#
# set_host_containerd_conf_file(): config file location per distribution.
#
test_set_host_containerd_conf_file() {
	local rc=0

	# Default location (e.g., kubeadm).
	host_containerd_conf_file=""
	host_containerd_conf_file_backup=""
	set_host_containerd_conf_file || rc=$?
	assert_rc "default path: no error" "${rc}" "0"
	assert_eq "default path" "${host_containerd_conf_file}" \
		"${host_etc}/containerd/config.toml"

	# RKE2 (issue #1000).
	mkdir -p "${host_var_lib}/rancher/rke2/agent/etc/containerd"
	touch "${host_var_lib}/rancher/rke2/agent/etc/containerd/config.toml"
	host_containerd_conf_file=""
	host_containerd_conf_file_backup=""
	set_host_containerd_conf_file || rc=$?
	assert_eq "RKE2 path" "${host_containerd_conf_file}" \
		"${host_var_lib}/rancher/rke2/agent/etc/containerd/config.toml"

	# k3s (bundles containerd 2.x). Start from a clean state: with both
	# distributions present, RKE2 takes precedence.
	rm -rf "${host_var_lib}/rancher/rke2"
	host_containerd_conf_file=""
	host_containerd_conf_file_backup=""
	mkdir -p "${host_var_lib}/rancher/k3s/agent/etc/containerd"
	touch "${host_var_lib}/rancher/k3s/agent/etc/containerd/config.toml"
	set_host_containerd_conf_file || rc=$?
	assert_eq "k3s path" "${host_containerd_conf_file}" \
		"${host_var_lib}/rancher/k3s/agent/etc/containerd/config.toml"
}

#
# get_containerd_config_version(): the top-level 'version' key only.
#
test_get_containerd_config_version() {
	local cfg="${tmpdir}/version.toml"

	printf 'version = 3\n\n[plugins."io.containerd.cri.v1.runtime".containerd]\n  default_runtime_name = "runc"\n' >"${cfg}"
	host_containerd_conf_file="${cfg}"
	assert_eq "top-level version 3" "$(get_containerd_config_version)" "3"

	# A 'version' key nested inside a table must not be mistaken for the
	# config version (configs without an explicit version behave as v2).
	printf '[some.plugin]\n  version = 3\n' >"${cfg}"
	assert_eq "nested version key ignored" "$(get_containerd_config_version)" "2"

	# No version key at all.
	printf '[plugins."io.containerd.cri.v1.runtime".containerd]\n  default_runtime_name = "runc"\n' >"${cfg}"
	assert_eq "missing version defaults to 2" "$(get_containerd_config_version)" "2"
}

#
# config_containerd_for_sysbox(): status codes and config updates.
#
test_config_containerd_for_sysbox() {
	if ! command -v dasel >/dev/null 2>&1; then
		echo "SKIP: config_containerd_for_sysbox tests (dasel not on PATH)"
		skip=$((skip + 1))
		return
	fi

	local rc=0
	local cfg="${tmpdir}/containerd.toml"

	# Start from a clean host state (the path tests above may have left
	# distribution config files behind).
	rm -rf "${host_var_lib}/rancher"

	# Config file not found.
	host_containerd_conf_file=""
	host_containerd_conf_file_backup=""
	mkdir -p "${tmpdir}/empty-etc"
	host_etc="${tmpdir}/empty-etc"
	config_containerd_for_sysbox >/dev/null 2>&1 || rc=$?
	assert_rc "missing config file: status 1" "${rc}" "1"
	host_etc="${host_root}/etc"

	# Version 3 config, containerd restart succeeds.
	printf 'version = 3\n' >"${cfg}"
	host_containerd_conf_file="${cfg}"
	host_containerd_conf_file_backup=""
	export SYSTEMCTL_STUB_RC=0
	rc=0
	config_containerd_for_sysbox >/dev/null 2>&1 || rc=$?
	assert_rc "v3 config, restart ok: status 0" "${rc}" "0"
	if grep -q 'sysbox-runc' "${cfg}"; then
		echo "PASS: v3 config contains sysbox-runc"
		pass=$((pass + 1))
	else
		echo "FAIL: v3 config does not contain sysbox-runc"
		fail=$((fail + 1))
	fi

	# Version 3 config with a stale version 2 sysbox-runc entry: the stale
	# entry must be removed (issue #1068).
	printf 'version = 3\n\n[plugins."io.containerd.grpc.v1.cri".containerd.runtimes.sysbox-runc]\n  runtime_type = "io.containerd.runc.v2"\n' >"${cfg}"
	host_containerd_conf_file="${cfg}"
	host_containerd_conf_file_backup=""
	rc=0
	config_containerd_for_sysbox >/dev/null 2>&1 || rc=$?
	assert_rc "stale v2 entry: status 0" "${rc}" "0"
	if grep -q 'io.containerd.grpc.v1.cri.*sysbox-runc' "${cfg}"; then
		echo "FAIL: stale version 2 sysbox-runc entry still present"
		fail=$((fail + 1))
	else
		echo "PASS: stale version 2 sysbox-runc entry removed"
		pass=$((pass + 1))
	fi

	# Containerd restart fails (e.g., RKE2/k3s without containerd.service):
	# status 3 so callers don't wait for the runtime handler.
	printf 'version = 3\n' >"${cfg}"
	host_containerd_conf_file="${cfg}"
	host_containerd_conf_file_backup=""
	export SYSTEMCTL_STUB_RC=1
	rc=0
	config_containerd_for_sysbox >/dev/null 2>&1 || rc=$?
	assert_rc "restart failed: status 3" "${rc}" "3"
	export SYSTEMCTL_STUB_RC=0
}

#
# wait_for_sysbox_runtime_handler(): success, empty answer, kubectl error.
#
test_wait_for_sysbox_runtime_handler() {
	local rc=0
	local err_log="${tmpdir}/wait-err.log"

	# The kubelet reports the handler.
	export KUBECTL_STUB_OUTPUT="runc sysbox-runc"
	export KUBECTL_STUB_RC=0
	rc=0
	wait_for_sysbox_runtime_handler >/dev/null 2>&1 || rc=$?
	assert_rc "handler reported: status 0" "${rc}" "0"

	# kubectl succeeds but the handler isn't there yet: keep waiting (give
	# up immediately with a zero timeout), and don't report a kubectl error.
	export KUBECTL_STUB_OUTPUT=""
	export KUBECTL_STUB_RC=0
	export SYSBOX_RUNTIME_HANDLER_TIMEOUT=0
	rc=0
	wait_for_sysbox_runtime_handler >/dev/null 2>"${err_log}" || rc=$?
	assert_rc "no handler yet: timeout status 1" "${rc}" "1"
	if grep -q "kubectl get node failed" "${err_log}"; then
		echo "FAIL: empty answer reported as a kubectl error"
		fail=$((fail + 1))
	else
		echo "PASS: empty answer distinguished from kubectl error"
		pass=$((pass + 1))
	fi

	# kubectl fails (e.g., RBAC): surface the error and give up.
	export KUBECTL_STUB_OUTPUT="Error from server (Forbidden): nodes is forbidden"
	export KUBECTL_STUB_RC=1
	rc=0
	wait_for_sysbox_runtime_handler >/dev/null 2>"${err_log}" || rc=$?
	assert_rc "kubectl error: timeout status 1" "${rc}" "1"
	if grep -q "kubectl get node failed" "${err_log}" &&
		grep -q "Forbidden" "${err_log}"; then
		echo "PASS: kubectl error surfaced with diagnostics"
		pass=$((pass + 1))
	else
		echo "FAIL: kubectl error not surfaced"
		fail=$((fail + 1))
	fi
	unset SYSBOX_RUNTIME_HANDLER_TIMEOUT KUBECTL_STUB_OUTPUT KUBECTL_STUB_RC
}

#
# patch_containerd_conf_template() and remove_containerd_sysbox_runc_tmpl_section():
# RKE2/k3s template handling (the config file is regenerated from the
# template on every service start, issue #1000).
#
test_containerd_conf_template() {
	local rc=0
	local conf_dir="${host_var_lib}/rancher/k3s/agent/etc/containerd"
	mkdir -p "${conf_dir}"
	local tmpl="${conf_dir}/config.toml.tmpl"

	# Non-template-managed hosts (e.g., /etc/containerd) are a no-op.
	host_containerd_conf_file="${host_etc}/containerd/config.toml"
	host_containerd_conf_file_backup=""
	rc=0
	patch_containerd_conf_template || rc=$?
	assert_rc "non-rancher host: no-op" "${rc}" "0"

	# RKE2/k3s host without a template: warn about the limitation and fail.
	host_containerd_conf_file="${conf_dir}/config.toml"
	host_containerd_conf_file_backup="${host_containerd_conf_file}.orig"
	printf 'version = 3\n' >"${host_containerd_conf_file}"
	rm -f "${tmpl}" "${tmpl}.sysbox-bak"
	local err_log="${tmpdir}/tmpl-err.log"
	rc=0
	patch_containerd_conf_template 2>"${err_log}" || rc=$?
	assert_rc "missing template: status 1" "${rc}" "1"
	if grep -q "ephemeral" "${err_log}"; then
		echo "PASS: missing template warns about the limitation"
		pass=$((pass + 1))
	else
		echo "FAIL: missing template did not warn"
		fail=$((fail + 1))
	fi

	# Template present: the section is appended (version 3 config), a backup
	# is kept, and rerunning is idempotent.
	printf 'version = 3\n\n{{ if .AgentConfig }}\n# templated line\n{{ end }}\n' >"${tmpl}"
	rc=0
	patch_containerd_conf_template >/dev/null 2>&1 || rc=$?
	assert_rc "template patched: status 0" "${rc}" "0"

	if grep -q '\[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.sysbox-runc\]' "${tmpl}" &&
		grep -q 'BinaryName = "/usr/bin/sysbox-runc"' "${tmpl}"; then
		echo "PASS: v3 sysbox-runc section appended to template"
		pass=$((pass + 1))
	else
		echo "FAIL: v3 sysbox-runc section missing from template"
		fail=$((fail + 1))
	fi
	if [ -f "${tmpl}.sysbox-bak" ] && grep -q "templated line" "${tmpl}.sysbox-bak"; then
		echo "PASS: template backup kept"
		pass=$((pass + 1))
	else
		echo "FAIL: template backup missing or wrong"
		fail=$((fail + 1))
	fi

	# Idempotency: a second run must not duplicate the section.
	rc=0
	patch_containerd_conf_template >/dev/null 2>&1 || rc=$?
	assert_rc "second patch: status 0" "${rc}" "0"
	local occurrences
	occurrences=$(grep -c 'runtimes.sysbox-runc\]' "${tmpl}")
	assert_eq "second patch does not duplicate" "${occurrences}" "1"

	# A template that already carries a user-maintained sysbox-runc section
	# (no sysbox marker) is left alone.
	printf 'version = 3\n[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.sysbox-runc]\n  runtime_type = "io.containerd.runc.v2"\n' >"${tmpl}"
	rm -f "${tmpl}.sysbox-bak"
	rc=0
	patch_containerd_conf_template >/dev/null 2>&1 || rc=$?
	assert_rc "user-managed section: status 0" "${rc}" "0"
	occurrences=$(grep -c 'runtimes.sysbox-runc\]' "${tmpl}")
	assert_eq "user-managed section not duplicated" "${occurrences}" "1"

	# Cleanup removes the marked block appended by sysbox, and keeps the
	# user content around it.
	printf 'version = 3\n# user content\n' >"${tmpl}"
	rm -f "${tmpl}.sysbox-bak"
	patch_containerd_conf_template >/dev/null 2>&1 || true
	rc=0
	remove_containerd_sysbox_runc_tmpl_section || rc=$?
	assert_rc "marked block removed: status 0" "${rc}" "0"
	if grep -q "user content" "${tmpl}" && ! grep -q "sysbox-runc" "${tmpl}"; then
		echo "PASS: cleanup keeps user content, drops the appended block"
		pass=$((pass + 1))
	else
		echo "FAIL: cleanup did not restore the template"
		fail=$((fail + 1))
	fi
	rc=0
	remove_containerd_sysbox_runc_tmpl_section || rc=$?
	assert_rc "cleanup without marker: status 1" "${rc}" "1"
}

test_set_host_containerd_conf_file
test_get_containerd_config_version
test_config_containerd_for_sysbox
test_containerd_conf_template
test_wait_for_sysbox_runtime_handler

echo
echo "${pass} passed, ${fail} failed, ${skip} skipped"

if [ "${fail}" -ne 0 ]; then
	exit 1
fi