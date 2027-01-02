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
# dasel (v1.x) for the containerd config tests. The binary can be pinned via
# DASSEL_BIN; otherwise dasel from the incoming PATH is used. The containerd
# config tests skip when no dasel is available (see the per-test guards).
#
if [ -z "${DASSEL_BIN:-}" ]; then
	DASSEL_BIN="$(command -v dasel 2>/dev/null || true)"
fi
if [ -n "${DASSEL_BIN:-}" ] && [ -x "${DASSEL_BIN}" ]; then
	ln -sf "${DASSEL_BIN}" "${stub_bin}/dasel"
fi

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

	# Version 4 config (the containerd 2.3+/2.4 default): the CRI section
	# containerd reads is the same as for version 3, so the runtime must be
	# registered in plugins."io.containerd.cri.v1.runtime", not in the
	# legacy version 2 section.
	printf 'version = 4\n' >"${cfg}"
	host_containerd_conf_file="${cfg}"
	host_containerd_conf_file_backup=""
	rc=0
	config_containerd_for_sysbox >/dev/null 2>&1 || rc=$?
	assert_rc "v4 config, restart ok: status 0" "${rc}" "0"
	if grep -q '\[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.sysbox-runc\]' "${cfg}"; then
		echo "PASS: v4 config registers sysbox-runc in the cri.v1.runtime section"
		pass=$((pass + 1))
	else
		echo "FAIL: v4 config does not register sysbox-runc in the cri.v1.runtime section"
		fail=$((fail + 1))
	fi
	if grep -q 'io.containerd.grpc.v1.cri.*sysbox-runc' "${cfg}"; then
		echo "FAIL: v4 config registered sysbox-runc in the legacy v2 section"
		fail=$((fail + 1))
	else
		echo "PASS: v4 config leaves the legacy v2 section alone"
		pass=$((pass + 1))
	fi

	# Version 4 config: SystemdCgroup must be read from the version 3+ CRI
	# section (the default runtime's value) and copied to sysbox-runc.
	printf 'version = 4\n\n[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.runc.options]\n  SystemdCgroup = true\n' >"${cfg}"
	host_containerd_conf_file="${cfg}"
	host_containerd_conf_file_backup=""
	rc=0
	config_containerd_for_sysbox >/dev/null 2>&1 || rc=$?
	assert_rc "v4 SystemdCgroup copy: status 0" "${rc}" "0"
	if awk '/sysbox-runc.options\]/,/^\s*$/' "${cfg}" | grep -q 'SystemdCgroup = true'; then
		echo "PASS: v4 sysbox-runc inherits SystemdCgroup = true from the cri.v1.runtime section"
		pass=$((pass + 1))
	else
		echo "FAIL: v4 sysbox-runc did not inherit SystemdCgroup = true"
		fail=$((fail + 1))
	fi

	# Version 4 config with a stale version 2 sysbox-runc entry: the stale
	# entry must be removed as well.
	printf 'version = 4\n\n[plugins."io.containerd.grpc.v1.cri".containerd.runtimes.sysbox-runc]\n  runtime_type = "io.containerd.runc.v2"\n' >"${cfg}"
	host_containerd_conf_file="${cfg}"
	host_containerd_conf_file_backup=""
	rc=0
	config_containerd_for_sysbox >/dev/null 2>&1 || rc=$?
	assert_rc "v4 stale v2 entry: status 0" "${rc}" "0"
	if grep -q 'io.containerd.grpc.v1.cri.*sysbox-runc' "${cfg}"; then
		echo "FAIL: stale version 2 sysbox-runc entry still present on a v4 config"
		fail=$((fail + 1))
	else
		echo "PASS: stale version 2 sysbox-runc entry removed on a v4 config"
		pass=$((pass + 1))
	fi

	# Version 2 config (containerd 1.x): the runtime must be registered in
	# the legacy version 2 section.
	printf 'version = 2\n' >"${cfg}"
	host_containerd_conf_file="${cfg}"
	host_containerd_conf_file_backup=""
	rc=0
	config_containerd_for_sysbox >/dev/null 2>&1 || rc=$?
	assert_rc "v2 config, restart ok: status 0" "${rc}" "0"
	if grep -q '\[plugins."io.containerd.grpc.v1.cri".containerd.runtimes.sysbox-runc\]' "${cfg}"; then
		echo "PASS: v2 config registers sysbox-runc in the grpc.v1.cri section"
		pass=$((pass + 1))
	else
		echo "FAIL: v2 config does not register sysbox-runc in the grpc.v1.cri section"
		fail=$((fail + 1))
	fi

	# Containerd restart fails on a non-RKE2/k3s host: status 3 so callers
	# don't wait for the runtime handler.
	printf 'version = 3\n' >"${cfg}"
	host_containerd_conf_file="${cfg}"
	host_containerd_conf_file_backup=""
	export SYSTEMCTL_STUB_RC=1
	rc=0
	config_containerd_for_sysbox >/dev/null 2>&1 || rc=$?
	assert_rc "restart failed (non-rancher): status 3" "${rc}" "3"
	export SYSTEMCTL_STUB_RC=0

	# RKE2/k3s node: containerd is managed by the k3s/rke2 service (no
	# containerd.service); a failed restart reports status 4 (the managed
	# service must be restarted manually), not the generic status 3.
	rm -rf "${host_var_lib}/rancher"
	mkdir -p "${host_var_lib}/rancher/k3s/agent/etc/containerd"
	cfg="${host_var_lib}/rancher/k3s/agent/etc/containerd/config.toml"
	printf 'version = 3\n' >"${cfg}"
	host_containerd_conf_file="${cfg}"
	host_containerd_conf_file_backup=""
	export SYSTEMCTL_STUB_RC=1
	rc=0
	config_containerd_for_sysbox >/dev/null 2>&1 || rc=$?
	assert_rc "rancher restart failed: status 4" "${rc}" "4"
	export SYSTEMCTL_STUB_RC=0
	rm -rf "${host_var_lib}/rancher"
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
# get_containerd_conf_template(): pick the template the RKE2/k3s service
# actually applies (config.toml.tmpl vs config-v3.toml.tmpl), issue #1000.
#
test_get_containerd_conf_template() {
	local dir="${tmpdir}/tmpl-select"
	rm -rf "${dir}"
	mkdir -p "${dir}"
	local conf="${dir}/config.toml"
	local v2tmpl="${dir}/config.toml.tmpl"
	local v3tmpl="${dir}/config-v3.toml.tmpl"

	# Only config.toml.tmpl present -> it wins.
	printf 'version = 2\n' >"${conf}"
	touch "${v2tmpl}"
	host_containerd_conf_file="${conf}"
	assert_eq "only config.toml.tmpl" "$(get_containerd_conf_template)" "${v2tmpl}"

	# Both present on a version 3 host -> config-v3.toml.tmpl wins (the
	# service applies it and ignores config.toml.tmpl; verified on k3s
	# v1.37.4).
	printf '# DO NOT EDIT. Use config-v3.toml.tmpl instead.\nversion = 3\n' >"${conf}"
	touch "${v3tmpl}"
	host_containerd_conf_file="${conf}"
	assert_eq "both templates, v3 host: config-v3.toml.tmpl wins" "$(get_containerd_conf_template)" "${v3tmpl}"

	# Both present while the config is still version 2 (generated from
	# config.toml.tmpl before config-v3.toml.tmpl appeared) -> the service
	# still applies config-v3.toml.tmpl (verified: regardless of file
	# creation order), so that is the template to patch.
	printf 'version = 2\n' >"${conf}"
	host_containerd_conf_file="${conf}"
	assert_eq "both templates, v2 config: config-v3.toml.tmpl wins" "$(get_containerd_conf_template)" "${v3tmpl}"
	rm -f "${v2tmpl}"

	# Only config-v3.toml.tmpl + a version 3 config -> config-v3.toml.tmpl.
	printf 'version = 3\n' >"${conf}"
	host_containerd_conf_file="${conf}"
	assert_eq "only config-v3 + v3 config" "$(get_containerd_conf_template)" "${v3tmpl}"

	# v2 header left over from a removed config.toml.tmpl, with
	# config-v3.toml.tmpl present -> the service applies config-v3.toml.tmpl
	# (version 3).
	printf '# DO NOT EDIT. Use config.toml.tmpl instead.\nversion = 2\n' >"${conf}"
	host_containerd_conf_file="${conf}"
	assert_eq "v2 header, only config-v3 tmpl" "$(get_containerd_conf_template)" "${v3tmpl}"
	rm -f "${v3tmpl}"

	# k3s v1.37 generated config (version 3 + "Use config-v3.toml.tmpl"
	# header) with no template present -> selects config-v3.toml.tmpl (the
	# path may not exist; the caller warns about ephemeral registration).
	rm -f "${v3tmpl}"
	printf '# This config was generated by k3s.\n# DO NOT EDIT. Use config-v3.toml.tmpl instead.\nversion = 3\n' >"${conf}"
	host_containerd_conf_file="${conf}"
	assert_eq "v1.37 header, no template" "$(get_containerd_conf_template)" "${v3tmpl}"

	# Header points at config-v3.toml.tmpl even without an explicit version
	# key (the version defaults to 2, the header overrides the choice).
	printf '# DO NOT EDIT. Use config-v3.toml.tmpl instead.\n' >"${conf}"
	host_containerd_conf_file="${conf}"
	assert_eq "header only, no version key" "$(get_containerd_conf_template)" "${v3tmpl}"

	# Version 2 config, no templates -> defaults to the config.toml.tmpl path.
	rm -f "${v3tmpl}"
	printf 'version = 2\n' >"${conf}"
	host_containerd_conf_file="${conf}"
	assert_eq "v2 config, no template" "$(get_containerd_conf_template)" "${v2tmpl}"
}

#
# patch_containerd_conf_template() and remove_containerd_sysbox_runc_tmpl_section():
# RKE2/k3s template handling (the config file is regenerated from the
# template on every service start, issue #1000).
#
test_containerd_conf_template() {
	local rc=0
	local occurrences
	local conf_dir="${host_var_lib}/rancher/k3s/agent/etc/containerd"
	local v2tmpl="${conf_dir}/config.toml.tmpl"
	local v3tmpl="${conf_dir}/config-v3.toml.tmpl"
	local conf="${conf_dir}/config.toml"
	local err_log

	# Non-template-managed hosts (e.g., /etc/containerd) are a no-op.
	rm -rf "${host_var_lib}/rancher"
	host_containerd_conf_file="${host_etc}/containerd/config.toml"
	host_containerd_conf_file_backup=""
	rc=0
	patch_containerd_conf_template || rc=$?
	assert_rc "non-rancher host: no-op" "${rc}" "0"

	# k3s v3 host with config-v3.toml.tmpl: the version 3 section is appended,
	# a per-template backup is kept, and rerunning is idempotent.
	rm -rf "${conf_dir}"
	mkdir -p "${conf_dir}"
	printf 'version = 3\n\n{{ if .AgentConfig }}\n# templated line\n{{ end }}\n' >"${conf}"
	printf 'version = 3\n# user tmpl content\n' >"${v3tmpl}"
	host_containerd_conf_file="${conf}"
	host_containerd_conf_file_backup="${conf}.orig"
	rc=0
	patch_containerd_conf_template >/dev/null 2>&1 || rc=$?
	assert_rc "v3 template patched: status 0" "${rc}" "0"
	if grep -q '\[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.sysbox-runc\]' "${v3tmpl}" &&
		grep -q 'BinaryName = "/usr/bin/sysbox-runc"' "${v3tmpl}"; then
		echo "PASS: v3 sysbox-runc section appended to config-v3.toml.tmpl"
		pass=$((pass + 1))
	else
		echo "FAIL: v3 sysbox-runc section missing from config-v3.toml.tmpl"
		fail=$((fail + 1))
	fi
	if [ -f "${v3tmpl}.sysbox-bak" ] && grep -q "user tmpl content" "${v3tmpl}.sysbox-bak"; then
		echo "PASS: v3 template backup kept"
		pass=$((pass + 1))
	else
		echo "FAIL: v3 template backup missing or wrong"
		fail=$((fail + 1))
	fi
	rc=0
	patch_containerd_conf_template >/dev/null 2>&1 || rc=$?
	assert_rc "v3 template second patch: status 0" "${rc}" "0"
	occurrences=$(grep -c 'runtimes.sysbox-runc\]' "${v3tmpl}")
	assert_eq "v3 template second patch does not duplicate" "${occurrences}" "1"

	# k3s v2 host with config.toml.tmpl: the version 2 section is appended
	# (the service generates a version 2 config from config.toml.tmpl).
	rm -f "${v3tmpl}" "${v3tmpl}.sysbox-bak" "${v2tmpl}" "${v2tmpl}.sysbox-bak"
	printf 'version = 2\n' >"${conf}"
	printf 'version = 2\n# user v2 tmpl\n' >"${v2tmpl}"
	host_containerd_conf_file="${conf}"
	rc=0
	patch_containerd_conf_template >/dev/null 2>&1 || rc=$?
	assert_rc "v2 template patched: status 0" "${rc}" "0"
	if grep -q '\[plugins."io.containerd.grpc.v1.cri".containerd.runtimes.sysbox-runc\]' "${v2tmpl}"; then
		echo "PASS: v2 sysbox-runc section appended to config.toml.tmpl"
		pass=$((pass + 1))
	else
		echo "FAIL: v2 sysbox-runc section missing from config.toml.tmpl"
		fail=$((fail + 1))
	fi

	# Both templates present: the service applies config-v3.toml.tmpl and
	# ignores config.toml.tmpl (verified on k3s v1.37.4, regardless of file
	# creation order), so the version 3 section goes into
	# config-v3.toml.tmpl and config.toml.tmpl is left untouched.
	rm -f "${v2tmpl}" "${v2tmpl}.sysbox-bak"
	printf 'version = 2\n' >"${conf}"
	printf 'version = 2\n' >"${v2tmpl}"
	printf 'version = 3\n' >"${v3tmpl}"
	host_containerd_conf_file="${conf}"
	rc=0
	patch_containerd_conf_template >/dev/null 2>&1 || rc=$?
	assert_rc "both templates: status 0" "${rc}" "0"
	if grep -q 'runtimes.sysbox-runc\]' "${v3tmpl}" &&
		grep -q 'plugins."io.containerd.cri.v1.runtime"' "${v3tmpl}" &&
		! grep -q 'sysbox-runc' "${v2tmpl}"; then
		echo "PASS: both templates -> config-v3.toml.tmpl patched, config.toml.tmpl untouched"
		pass=$((pass + 1))
	else
		echo "FAIL: both templates -> wrong template patched"
		fail=$((fail + 1))
	fi

	# No applicable template on a v3 host: warn about ephemeral registration,
	# fail (status 1), and do NOT create config.toml.tmpl (that would make the
	# service downgrade the config to version 2).
	rm -rf "${conf_dir}"
	mkdir -p "${conf_dir}"
	printf 'version = 3\n' >"${conf}"
	host_containerd_conf_file="${conf}"
	host_containerd_conf_file_backup="${conf}.orig"
	err_log="${tmpdir}/tmpl-err.log"
	rc=0
	patch_containerd_conf_template 2>"${err_log}" || rc=$?
	assert_rc "no template on v3 host: status 1" "${rc}" "1"
	if grep -q "ephemeral" "${err_log}"; then
		echo "PASS: no template warns about ephemeral registration"
		pass=$((pass + 1))
	else
		echo "FAIL: no template did not warn"
		fail=$((fail + 1))
	fi
	if [ ! -f "${v2tmpl}" ]; then
		echo "PASS: config.toml.tmpl not created on a v3 host"
		pass=$((pass + 1))
	else
		echo "FAIL: config.toml.tmpl was created on a v3 host"
		fail=$((fail + 1))
	fi

	# A template that already carries a user-maintained sysbox-runc section
	# (no sysbox marker) is left alone.
	printf 'version = 3\n[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.sysbox-runc]\n  runtime_type = "io.containerd.runc.v2"\n' >"${v3tmpl}"
	rm -f "${v3tmpl}.sysbox-bak"
	host_containerd_conf_file="${conf}"
	rc=0
	patch_containerd_conf_template >/dev/null 2>&1 || rc=$?
	assert_rc "user-managed section: status 0" "${rc}" "0"
	occurrences=$(grep -c 'runtimes.sysbox-runc\]' "${v3tmpl}")
	assert_eq "user-managed section not duplicated" "${occurrences}" "1"

	# Cleanup removes the marked block appended to config-v3.toml.tmpl, and
	# keeps the user content around it.
	printf 'version = 3\n# user content\n' >"${v3tmpl}"
	rm -f "${v3tmpl}.sysbox-bak"
	patch_containerd_conf_template >/dev/null 2>&1 || true
	rc=0
	remove_containerd_sysbox_runc_tmpl_section || rc=$?
	assert_rc "v3 marked block removed: status 0" "${rc}" "0"
	if grep -q "user content" "${v3tmpl}" && ! grep -q "sysbox-runc" "${v3tmpl}"; then
		echo "PASS: cleanup keeps user content, drops the appended block (v3)"
		pass=$((pass + 1))
	else
		echo "FAIL: cleanup did not restore the v3 template"
		fail=$((fail + 1))
	fi

	# Cleanup also removes a block appended to config.toml.tmpl.
	printf 'version = 2\n# user v2\n' >"${v2tmpl}"
	rm -f "${v2tmpl}.sysbox-bak"
	patch_containerd_conf_template >/dev/null 2>&1 || true
	rc=0
	remove_containerd_sysbox_runc_tmpl_section || rc=$?
	assert_rc "v2 marked block removed: status 0" "${rc}" "0"
	if grep -q "user v2" "${v2tmpl}" && ! grep -q "sysbox-runc" "${v2tmpl}"; then
		echo "PASS: cleanup keeps user content, drops the appended block (v2)"
		pass=$((pass + 1))
	else
		echo "FAIL: cleanup did not restore the v2 template"
		fail=$((fail + 1))
	fi

	rc=0
	remove_containerd_sysbox_runc_tmpl_section || rc=$?
	assert_rc "cleanup without marker: status 1" "${rc}" "1"

	# RKE2 path symmetry: the same selection/patch/remove logic applies under
	# the rke2 config directory (RKE2 1.33+ on containerd 2.x).
	rm -rf "${host_var_lib}/rancher"
	local rke2_dir="${host_var_lib}/rancher/rke2/agent/etc/containerd"
	local rke2_conf="${rke2_dir}/config.toml"
	local rke2_v3="${rke2_dir}/config-v3.toml.tmpl"
	mkdir -p "${rke2_dir}"
	printf 'version = 3\n' >"${rke2_conf}"
	printf 'version = 3\n# rke2 tmpl\n' >"${rke2_v3}"
	host_containerd_conf_file="${rke2_conf}"
	host_containerd_conf_file_backup="${rke2_conf}.orig"
	rc=0
	patch_containerd_conf_template >/dev/null 2>&1 || rc=$?
	assert_rc "rke2 v3 template patched: status 0" "${rc}" "0"
	if grep -q 'runtimes.sysbox-runc\]' "${rke2_v3}"; then
		echo "PASS: rke2 v3 template patched"
		pass=$((pass + 1))
	else
		echo "FAIL: rke2 v3 template not patched"
		fail=$((fail + 1))
	fi
	rc=0
	remove_containerd_sysbox_runc_tmpl_section || rc=$?
	assert_rc "rke2 marked block removed: status 0" "${rc}" "0"
	rm -rf "${host_var_lib}/rancher"
}

#
# is_supported_k8s_version(): the supported-version gate (v1.32-v1.37), the
# EOL message, and rejection of unknown/newer versions.
#
test_is_supported_k8s_version() {
	local rc=0
	local v
	for v in v1.32 v1.33 v1.34 v1.35 v1.36 v1.37; do
		k8s_version="$v"
		rc=0
		is_supported_k8s_version >/dev/null 2>&1 || rc=$?
		assert_rc "supported k8s version ${v}" "${rc}" "0"
	done

	# EOL versions are rejected (with a message).
	k8s_version="v1.31"
	rc=0
	is_supported_k8s_version >/dev/null 2>&1 || rc=$?
	assert_rc "EOL k8s version v1.31 rejected" "${rc}" "1"

	# Unknown/newer versions are rejected.
	k8s_version="v1.38"
	rc=0
	is_supported_k8s_version >/dev/null 2>&1 || rc=$?
	assert_rc "unknown k8s version v1.38 rejected" "${rc}" "1"
}

test_set_host_containerd_conf_file
test_get_containerd_config_version
test_get_containerd_conf_template
test_config_containerd_for_sysbox
test_containerd_conf_template
test_is_supported_k8s_version
test_wait_for_sysbox_runtime_handler

echo
echo "${pass} passed, ${fail} failed, ${skip} skipped"

if [ "${fail}" -ne 0 ]; then
	exit 1
fi