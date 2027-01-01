#!/bin/bash

#
# Copyright 2019-2023 Nestybox, Inc.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#    https://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.
#

#
# Script to install or remove Sysbox (CE) and Sysbox-EE on a Kubernetes node.
# The script assumes it will run inside the sysbox deploy daemonset container,
# and that several host directories are mounted onto the container. The script
# requires full root privileges on the host (e.g., CAP_SYS_ADMIN + write access
# to /proc) in order to install Sysbox on it.
#
# Note: inspired by kata-deploy (github.com/kata-containers/packaging/tree/master/kata-deploy)
#

set -o errexit
set -o pipefail
set -o nounset

# The Sysbox edition to install: Sysbox (CE) or Sysbox-EE.
sysbox_edition=""
# The Sysbox version to install; append "-0" if it doesn't have a patch number.
sysbox_version=$(echo "$SYSBOX_VERSION" | sed '/-[0-9]/!s/.*/&-0/')

# The daemonset Dockerfile places sysbox artifacts here
sysbox_artifacts="/opt/sysbox"
crio_artifacts="/opt/crio-deploy"

# The daemonset spec will set up these mounts.
host_systemd="/mnt/host/lib/systemd/system"
host_sysctl="/mnt/host/lib/sysctl.d"
host_bin="/mnt/host/usr/bin"
host_lib_mod="/mnt/host/usr/lib/modules-load.d"
host_local_bin="/mnt/host/usr/local/bin"
host_etc="/mnt/host/etc"
host_os_release="/mnt/host/os-release"
host_crio_conf_file="${host_etc}/crio/crio.conf"
host_crio_conf_file_backup="${host_crio_conf_file}.orig"
# The host's containerd config file. Resolved at runtime by
# set_host_containerd_conf_file(), since the location differs on RKE2
# (issue #1000).
host_containerd_conf_file=""
host_containerd_conf_file_backup=""
host_run="/mnt/host/run"
host_var_lib="/mnt/host/var/lib"
host_var_lib_sysbox_deploy_k8s="${host_var_lib}/sysbox-deploy-k8s"

#
# Subid default values.
#
# Sysbox supports up 4K sys containers per K8s node, each with 64K subids.
#
# Historical note: prior to Docker's acquisition of Nesytbox, Sysbox-CE was
# limited to 16-pods-per-node via variable subid_alloc_min_range below, whereas
# Sysbox-EE was limited to 4K-pods-per-node. After Docker's acquisition of
# Nestybox (05/22) Sysbox-EE is no longer being offered and therefore Docker has
# decided to lift the Sysbox-CE limit to encourage adoption of Sysbox on K8s
# clusters (the limit will now be 4K-pods-per-node as it was in Sysbox-EE).
#
subid_alloc_min_start=100000
subid_alloc_min_range=268435456
subid_alloc_max_end=4294967295

# We use CRI-O's default user "containers" for the sub-id range (rather than
# user "sysbox").
subid_user="containers"
subid_def_file="${host_etc}/login.defs"
subuid_file="${host_etc}/subuid"
subgid_file="${host_etc}/subgid"

# Shiftfs
shiftfs_min_kernel_ver=5.4
shiftfs_max_kernel_ver=6.2

# Current OS distro and kernel release
os_distro_release=""
os_kernel_release=""

# System platform architecture
sys_arch=""

# Installation flags
do_sysbox_install="true"
do_sysbox_update="false"
do_crio_install="false"  # only set to true if containerd does not support user-namespaces with alternative runtimes.
do_kubelet_use_crio="false"
sysbox_install_in_progress="false"
# Set to true once containerd has been configured for the sysbox-runc
# runtime, so that the install flow can verify the runtime handler shows
# up at the kubelet before untainting the node (issue #1068).
sysbox_containerd_runtime="false"

#
# CRI-O Installation Functions
#

function deploy_crio_installer_service() {
	echo "Deploying CRI-O installer agent on the host ($k8s_version) ..."

	cp ${crio_artifacts}/bin/${k8s_version}/cri-o.${sys_arch}.tar.gz ${host_local_bin}/cri-o.${sys_arch}.tar.gz
	cp ${crio_artifacts}/bin/${k8s_version}/crio-patched ${host_local_bin}/crio-patched
	cp ${crio_artifacts}/bin/${k8s_version}/pinns-patched ${host_local_bin}/pinns-patched

	cp ${crio_artifacts}/scripts/crio-installer.sh ${host_local_bin}/crio-installer.sh
	cp ${crio_artifacts}/scripts/crio-extractor.sh ${host_local_bin}/crio-extractor.sh
	cp ${crio_artifacts}/systemd/crio-installer.service ${host_systemd}/crio-installer.service

	mkdir -p ${host_var_lib_sysbox_deploy_k8s}
	cp ${crio_artifacts}/config/etc_cni_net.d_200-loopback.conf ${host_var_lib_sysbox_deploy_k8s}/etc_cni_net.d_200-loopback.conf
	cp ${crio_artifacts}/config/etc_containers_registries.conf.d_000-shortnames.conf ${host_var_lib_sysbox_deploy_k8s}/etc_containers_registries.conf.d_000-shortnames.conf
	cp ${crio_artifacts}/config/etc_containers_storage.conf ${host_var_lib_sysbox_deploy_k8s}/etc_containers_storage.conf
	cp ${crio_artifacts}/config/etc_containers_registries.conf ${host_var_lib_sysbox_deploy_k8s}/etc_containers_registries.conf
	cp ${crio_artifacts}/config/etc_containers_registries.d_default.yaml ${host_var_lib_sysbox_deploy_k8s}/etc_containers_registries.d_default.yaml
	cp ${crio_artifacts}/config/etc_containers_policy.json ${host_var_lib_sysbox_deploy_k8s}/etc_containers_policy.json

	systemctl daemon-reload
	echo "Running CRI-O installer agent on the host (may take several seconds) ..."
	systemctl restart crio-installer.service
}

function remove_crio_installer_service() {
	echo "Removing CRI-O installer agent from the host ..."
	systemctl stop crio-installer.service
	systemctl disable crio-installer.service
	rm -f ${host_local_bin}/crio-installer.sh
	rm -f ${host_local_bin}/crio-extractor.sh
	rm -f ${host_systemd}/crio-installer.service

	systemctl daemon-reload
}

function deploy_crio_removal_service() {
	echo "Deploying CRI-O uninstaller ..."
	cp ${crio_artifacts}/scripts/crio-removal.sh ${host_local_bin}/crio-removal.sh
	cp ${crio_artifacts}/scripts/crio-extractor.sh ${host_local_bin}/crio-extractor.sh
	cp ${crio_artifacts}/systemd/crio-removal.service ${host_systemd}/crio-removal.service

	systemctl daemon-reload
	systemctl restart crio-removal.service
}

function remove_crio_removal_service() {
	echo "Removing the CRI-O uninstaller ..."
	systemctl stop crio-removal.service
	systemctl disable crio-removal.service
	rm -f ${host_local_bin}/crio-removal.sh
	rm -f ${host_local_bin}/crio-extractor.sh
	rm -f ${host_systemd}/crio-removal.service

	systemctl daemon-reload
}

function deploy_kubelet_config_service() {
	echo "Deploying Kubelet config agent on the host ..."
	mkdir -p ${host_var_lib_sysbox_deploy_k8s}
	cp ${crio_artifacts}/scripts/kubelet-config-helper.sh ${host_local_bin}/kubelet-config-helper.sh
	cp ${crio_artifacts}/systemd/kubelet-config-helper.service ${host_systemd}/kubelet-config-helper.service
	cp ${crio_artifacts}/config/crio-kubelet-options ${host_var_lib_sysbox_deploy_k8s}/crio-kubelet-options

	cp /usr/local/bin/crictl ${host_local_bin}/sysbox-deploy-k8s-crictl

	echo "Running Kubelet config agent on the host (will restart Kubelet and temporary bring down all pods on this node for ~1 min) ..."
	systemctl daemon-reload
	systemctl restart kubelet-config-helper.service
}

function remove_kubelet_config_service() {
	echo "Stopping the Kubelet config agent on the host ..."
	systemctl stop kubelet-config-helper.service
	systemctl disable kubelet-config-helper.service

	echo "Removing Kubelet config agent from the host ..."
	rm -f ${host_local_bin}/kubelet-config-helper.sh
	rm -f ${host_systemd}/kubelet-config-helper.service
	rm -f ${host_local_bin}/sysbox-deploy-k8s-crictl
	systemctl daemon-reload
}

function deploy_kubelet_unconfig_service() {
	echo "Deploying Kubelet unconfig agent on the host ..."

	cp ${crio_artifacts}/scripts/kubelet-unconfig-helper.sh ${host_local_bin}/kubelet-unconfig-helper.sh
	cp ${crio_artifacts}/systemd/kubelet-unconfig-helper.service ${host_systemd}/kubelet-unconfig-helper.service
	cp /usr/local/bin/crictl ${host_local_bin}/sysbox-deploy-k8s-crictl

	echo "Running Kubelet unconfig agent on the host (will restart Kubelet and temporary bring down all pods on this node for ~1 min) ..."
	systemctl daemon-reload
	systemctl restart kubelet-unconfig-helper.service
}

function remove_kubelet_unconfig_service() {
	echo "Stopping the Kubelet unconfig agent on the host ..."
	systemctl stop kubelet-unconfig-helper.service
	systemctl disable kubelet-unconfig-helper.service

	echo "Removing Kubelet unconfig agent from the host ..."
	rm -f ${host_local_bin}/kubelet-unconfig-helper.sh
	rm -f ${host_systemd}/kubelet-unconfig-helper.service
	rm -f ${host_local_bin}/sysbox-deploy-k8s-crictl
	systemctl daemon-reload
}

function config_crio() {
	echo "Configuring CRI-O ..."

	touch ${host_crio_conf_file}
	if [ ! -f ${host_crio_conf_file_backup} ]; then
		cp ${host_crio_conf_file} ${host_crio_conf_file_backup}
	fi

	# Disable selinux for now.
	dasel put bool -f ${host_crio_conf_file} -p toml -m "crio.runtime.selinux" false

	# Add user "containers" to the /etc/subuid and /etc/subgid files
	get_subid_limits
	config_subid_range "$subuid_file" "$subid_alloc_min_range" "$subuid_min" "$subuid_max"
	config_subid_range "$subgid_file" "$subid_alloc_min_range" "$subgid_min" "$subgid_max"

	# Set capabilities to match default caps in containerd/docker
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "CHOWN"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "DAC_OVERRIDE"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "FSETID"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "FOWNER"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "SETUID"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "SETGID"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "SETPCAP"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "SETFCAP"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "NET_BIND_SERVICE"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "KILL"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "AUDIT_WRITE"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "NET_RAW"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "SYS_CHROOT"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.runtime.default_capabilities.[]' "MKNOD"

	# Set the default runtime to crio-runc.
	dasel put string -f ${host_crio_conf_file} -p toml -m "crio.runtime.default_runtime" "crio-runc"

	# Add crio-runc runtime and its monitor-path.
	dasel put object -f "${host_crio_conf_file}" -p toml -t string -t string -t string "crio.runtime.runtimes.crio-runc" \
		"runtime_path=/usr/local/bin/crio-runc" "runtime_type=oci" "monitor_path=/usr/local/bin/crio-conmon"

	# Create 'crio.image' table (required for 'pause_image' settings).
	dasel put document -f ${host_crio_conf_file} -p toml -m '.crio.image'

	# Create 'crio.network' table (required for 'network_dir' settings).
	dasel put document -f ${host_crio_conf_file} -p toml -m '.crio.network'

	# CRI-O puts a default limit of 1024 processes per pod; this is too small for
	# Sysbox pods, since these run sometimes complex software such as Docker,
	# K8s, etc. Thus we increase this to 16K processes per pod. Since the max
	# limit for Linux is 4M (see /proc/sys/kernel/pid_max), this allows up to
	# ~256 Sysbox containers each consuming 16K processes on a given host. It
	# also constraints a malicious container executing a fork bomb to 16K
	# processes, well below the kernel's max pid limit.
	dasel put int -f ${host_crio_conf_file} -p toml -m "crio.runtime.pids_limit" 16384
}

function restart_crio() {
	echo "Restarting CRI-O ..."
	systemctl restart crio
}

#
# Sysbox Installation Functions
#

function get_artifacts_dir() {

	local distro=$os_distro_release

	if [[ "$distro" == "ubuntu-24.04" ]] ||
		[[ "$distro" == "ubuntu-22.04" ]] ||
		[[ "$distro" == "ubuntu-21.10" ]] ||
		[[ "$distro" == "ubuntu-20.04" ]] ||
		[[ "$distro" == "ubuntu-18.04" ]] ||
		[[ "$distro" =~ "debian" ]]; then
		artifacts_dir="${sysbox_artifacts}/bin/generic"
	elif [[ "$distro" =~ "flatcar" ]]; then
		local release=$(echo $distro | cut -d"-" -f2)
		artifacts_dir="${sysbox_artifacts}/bin/flatcar-${release}"
	fi

	echo $artifacts_dir
}

function copy_sysbox_to_host() {

	local artifacts_dir=$(get_artifacts_dir)

	cp "${artifacts_dir}/sysbox-mgr" "${host_bin}/sysbox-mgr"
	cp "${artifacts_dir}/sysbox-fs" "${host_bin}/sysbox-fs"
	cp "${artifacts_dir}/sysbox-runc" "${host_bin}/sysbox-runc"

	# Keep track of the sysbox version installed on the host (upgrade purposes).
	echo "${sysbox_version}" >${host_var_lib_sysbox_deploy_k8s}/sysbox_installed_version
}

function rm_sysbox_from_host() {
	rm -f "${host_bin}/sysbox-mgr"
	rm -f "${host_bin}/sysbox-fs"
	rm -f "${host_bin}/sysbox-runc"

	# Remove sysbox from the /etc/subuid and /etc/subgid files
	sed -i '/sysbox:/d' "${host_etc}/subuid"
	sed -i '/sysbox:/d' "${host_etc}/subgid"

	rm -f "${host_var_lib_sysbox_deploy_k8s}/sysbox_installed_version"
}

function copy_sysbox_env_config_to_host() {
	cp "${sysbox_artifacts}/systemd/99-sysbox-sysctl.conf" "${host_sysctl}/99-sysbox-sysctl.conf"
	cp "${sysbox_artifacts}/systemd/50-sysbox-mod.conf" "${host_lib_mod}/50-sysbox-mod.conf"
}

function rm_conf_from_host() {
	rm -f "${host_sysctl}/99-sysbox-sysctl.conf"
	rm -f "${host_lib_mod}/50-sysbox-mod.conf"
}

function config_sysbox_env() {
	# Set the sysbox edition in the sysbox-mgr and sysbox-fs systemd unit files.
	sed -i "/^Environment=/ s|SYSBOX_EDITION=.*|SYSBOX_EDITION=${sysbox_edition}|" ${sysbox_artifacts}/systemd/sysbox-mgr.service
	sed -i "/^Environment=/ s|SYSBOX_EDITION=.*|SYSBOX_EDITION=${sysbox_edition}|" ${sysbox_artifacts}/systemd/sysbox-fs.service
}

# Update Sysbox's systemd unit files with the received configMap configuration
# corresponding to the sysbox-mgr and sysbox-fs services.
function config_sysbox() {
	if [ -n "$SYSBOX_MGR_CONFIG" ]; then
		sed -i "/^ExecStart=/ s|/usr/bin/sysbox-mgr|/usr/bin/sysbox-mgr ${SYSBOX_MGR_CONFIG}|" ${sysbox_artifacts}/systemd/sysbox-mgr.service
	fi

	if [ -n "$SYSBOX_FS_CONFIG" ]; then
		sed -i "/^ExecStart=/ s|/usr/bin/sysbox-fs|/usr/bin/sysbox-fs ${SYSBOX_FS_CONFIG}|" ${sysbox_artifacts}/systemd/sysbox-fs.service
	fi
}

function copy_sysbox_config_to_host() {
	cp "${sysbox_artifacts}/systemd/sysbox.service" "${host_systemd}/sysbox.service"
	cp "${sysbox_artifacts}/systemd/sysbox-mgr.service" "${host_systemd}/sysbox-mgr.service"
	cp "${sysbox_artifacts}/systemd/sysbox-fs.service" "${host_systemd}/sysbox-fs.service"
	systemctl daemon-reload
	systemctl enable sysbox.service
	systemctl enable sysbox-mgr.service
	systemctl enable sysbox-fs.service
}

function rm_systemd_units_from_host() {
	rm -f "${host_systemd}/sysbox.service"
	rm -f "${host_systemd}/sysbox-mgr.service"
	rm -f "${host_systemd}/sysbox-fs.service"
	systemctl daemon-reload
}

function apply_sysbox_env_config() {
	# Note: this requires CAP_SYS_ADMIN on the host
	echo "Configuring host sysctls ..."
	sysctl -p "${host_sysctl}/99-sysbox-sysctl.conf"
}

function start_sysbox() {
	echo "Starting $sysbox_edition ..."
	systemctl restart sysbox
	systemctl is-active --quiet sysbox
}

function stop_sysbox() {
	if systemctl is-active --quiet sysbox || systemctl is-enabled --quiet sysbox; then
		echo "Stopping $sysbox_edition ..."
		systemctl stop sysbox
	fi
}

function install_sysbox() {
	# Sysbox could potentially be already installed (during upgrades),
	# so stop it first to ensure that copy instructions below can
	# succeed.
	stop_sysbox

	echo "Installing $sysbox_edition on host ..."
	config_sysbox_env
	copy_sysbox_env_config_to_host
	apply_sysbox_env_config
	config_sysbox
	copy_sysbox_config_to_host
	copy_sysbox_to_host
	start_sysbox
}

function remove_sysbox() {
	echo "Removing $sysbox_edition from host ..."
	stop_sysbox
	rm_systemd_units_from_host
	rm_conf_from_host
	rm_sysbox_from_host
}

function deploy_sysbox_installer_helper() {
	echo "Deploying $sysbox_edition installer helper on the host ..."
	cp ${sysbox_artifacts}/scripts/sysbox-installer-helper.sh ${host_local_bin}/sysbox-installer-helper.sh
	cp ${sysbox_artifacts}/systemd/sysbox-installer-helper.service ${host_systemd}/sysbox-installer-helper.service
	systemctl daemon-reload
	echo "Running $sysbox_edition installer helper on the host (may take several seconds) ..."
	systemctl restart sysbox-installer-helper.service
}

function remove_sysbox_installer_helper() {
	echo "Stopping the $sysbox_edition installer helper on the host ..."
	systemctl stop sysbox-installer-helper.service
	systemctl disable sysbox-installer-helper.service
	echo "Removing $sysbox_edition installer helper from the host ..."
	rm -f ${host_local_bin}/sysbox-installer-helper.sh
	rm -f ${host_systemd}/sysbox-installer-helper.service
	systemctl daemon-reload
}

function deploy_sysbox_removal_helper() {
	echo "Deploying $sysbox_edition removal helper on the host..."
	cp ${sysbox_artifacts}/scripts/sysbox-removal-helper.sh ${host_local_bin}/sysbox-removal-helper.sh
	cp ${sysbox_artifacts}/systemd/sysbox-removal-helper.service ${host_systemd}/sysbox-removal-helper.service
	systemctl daemon-reload
	systemctl restart sysbox-removal-helper.service
}

function remove_sysbox_removal_helper() {
	echo "Removing the $sysbox_edition removal helper ..."
	systemctl stop sysbox-removal-helper.service
	systemctl disable sysbox-removal-helper.service
	rm -f ${host_local_bin}/sysbox-removal-helper.sh
	rm -f ${host_systemd}/sysbox-removal-helper.service
	systemctl daemon-reload
}

function install_sysbox_deps_flatcar() {

	# Expected vars layout:
	# * artifacts-dir == "/opt/sysbox/bin/flatcar-<release>"
	# * distro-release == "flatcar-<release>"
	local artifacts_dir=$(get_artifacts_dir)
	local distro_release=$(echo ${artifacts_dir} | cut -d"/" -f5)

	# Let's try to install from local store first.
	if [ -d "$artifacts_dir" ]; then
		echo "Copying shiftfs module and sysbox dependencies to host ..."
		cp ${artifacts_dir}/shiftfs.ko ${host_lib_mod}/shiftfs.ko
		cp ${artifacts_dir}/fusermount ${host_bin}/fusermount
		return
	fi

	# Otherwise fetch the binaries/dependencies from an external location.
	echo "Fetching / copying shiftfs module and sysbox dependencies to host ..."
	mkdir -p ${artifacts_dir}
	pushd ${artifacts_dir}/..
	curl -LJOSs https://github.com/nestybox/sysbox-flatcar-preview/releases/download/Sysbox-${distro_release}/${distro_release}.tar.gz
	if [ $? -ne 0 ]; then
		die "Unable to fetch Sysbox dependencies for ${distro_release} distribution. Exiting ..."
	fi

	tar -xf ${distro_release}.tar.gz
	rm -r ${distro_release}.tar.gz

	cp ${artifacts_dir}/shiftfs.ko ${host_lib_mod}/shiftfs.ko
	cp ${artifacts_dir}/fusermount ${host_bin}/fusermount
}

function install_sysbox_deps() {

	# The installation of sysbox dependencies on the host is done via the
	# sysbox-installer-helper agent, which is a systemd service that we drop on
	# the host and request systemd to start. This way the agent can install
	# packages on the host as needed. One of those dependencies is shiftfs, which
	# unlike the other dependencies, needs to be built from source on the host
	# machine (with the corresponding kernel headers, etc). The shiftfs sources
	# are included in the sysbox-deploy-k8s container image, and here we copy
	# them to the host machine (in dir /run/shiftfs_dkms). The
	# sysbox-installer-helper agent will build those sources on the host and
	# install shiftfs on the host kernel via dkms. For the specific case of
	# Flatcar, we carry a pre-built shiftfs binary as we can't easily build it
	# on the Flatcar host.

	echo "Installing Sysbox dependencies on host ..."

	local kversion=$(echo $os_kernel_release | cut -d "." -f1-2)
	if semver_lt $kversion 5.4; then
		echo "Skipping shiftfs installation (kernel version $kversion is below the min required for shiftfs ($shiftfs_min_kernel_ver))."
		return
	fi

	if host_flatcar_distro; then
		install_sysbox_deps_flatcar
	else
		if semver_ge $kversion 5.4 && semver_lt $kversion 5.8; then
			cp -r "/opt/shiftfs-k5.4" "$host_run/shiftfs-dkms"
			echo "Copied shiftfs-k5.4 sources to host (kernel version $kversion is >= 5.4 and < 5.8)."
		elif semver_ge $kversion 5.8 && semver_lt $kversion 5.11; then
			cp -r "/opt/shiftfs-k5.10" "$host_run/shiftfs-dkms"
			echo "Copied shiftfs-k5.10 sources to host (kernel version $kversion is >= 5.8 and < 5.11)."
		elif semver_ge $kversion 5.11 && semver_lt $kversion 5.13; then
			cp -r "/opt/shiftfs-k5.11" "$host_run/shiftfs-dkms"
			echo "Copied shiftfs-k5.11 sources to host (kernel version $kversion is >= 5.11 and < 5.13)."
		elif semver_ge $kversion 5.13 && semver_lt $kversion 5.15; then
			cp -r "/opt/shiftfs-k5.13" "$host_run/shiftfs-dkms"
			echo "Copied shiftfs-k5.13 sources to host (kernel version $kversion is >= 5.13 and < 5.15)."
		elif semver_ge $kversion 5.15 && semver_lt $kversion 5.17; then
			cp -r "/opt/shiftfs-k5.16" "$host_run/shiftfs-dkms"
			echo "Copied shiftfs-k5.16 sources to host (kernel version $kversion is >= 5.15 and < 5.17)."
		elif semver_ge $kversion 5.17 && semver_lt $kversion 5.18; then
			cp -r "/opt/shiftfs-k5.17" "$host_run/shiftfs-dkms"
			echo "Copied shiftfs-k5.17 sources to host (kernel version $kversion is 5.17)."
		elif semver_ge $kversion 5.18 && semver_lt $kversion 6.1; then
			cp -r "/opt/shiftfs-k5.18" "$host_run/shiftfs-dkms"
			echo "Copied shiftfs-k5.18 sources to host (kernel version $kversion is >= 5.18 and < 6.1)."
		elif semver_ge $kversion 6.1 && semver_lt $kversion 6.3; then
			cp -r "/opt/shiftfs-k6.1" "$host_run/shiftfs-dkms"
			echo "Copied shiftfs-k6.1 sources to host (kernel version $kversion is >= 6.1 and < 6.3)."
		else
			echo "Skipping shiftfs installation (kernel version $kversion is above the max required for shiftfs ($shiftfs_max_kernel_ver))."
			# dont copy shiftfs, but still proceed to install other deps
		fi
	fi

	deploy_sysbox_installer_helper
	remove_sysbox_installer_helper
}

function remove_sysbox_deps() {
	echo "Removing sysbox dependencies from host ..."

	deploy_sysbox_removal_helper
	remove_sysbox_removal_helper
	rm -rf "$host_run/shiftfs-dkms"
}

function get_subid_limits() {

	# Get subid defaults from /etc/login.defs

	subuid_min=$subid_alloc_min_start
	subuid_max=$subid_alloc_max_end
	subgid_min=$subid_alloc_min_start
	subgid_max=$subid_alloc_max_end

	if [ ! -f $subid_def_file ]; then
		return
	fi

	set +e
	res=$(grep "^SUB_UID_MIN" $subid_def_file 2>/dev/null)
	if [ $? -eq 0 ]; then
		subuid_min=$(echo $res | cut -d " " -f2)
	fi

	res=$(grep "^SUB_UID_MAX" $subid_def_file 2>/dev/null)
	if [ $? -eq 0 ]; then
		subuid_max=$(echo $res | cut -d " " -f2)
	fi

	res=$(grep "^SUB_GID_MIN" $subid_def_file 2>/dev/null)
	if [ $? -eq 0 ]; then
		subgid_min=$(echo $res | cut -d " " -f2)
	fi

	res=$(grep "^SUB_GID_MAX" $subid_def_file 2>/dev/null)
	if [ $? -eq 0 ]; then
		subgid_max=$(echo $res | cut -d " " -f2)
	fi
	set -e
}

function config_subid_range() {
	local subid_file=$1
	local subid_size=$2
	local subid_min=$3
	local subid_max=$4

	if [ ! -f $subid_file ] || [ ! -s $subid_file ]; then
		echo "$subid_user:$subid_min:$subid_size" >"${subid_file}"
		return
	fi

	readarray -t subid_entries <"${subid_file}"

	# if a large enough subid config already exists for user $subid_user, there
	# is nothing to do.

	for entry in "${subid_entries[@]}"; do
		user=$(echo $entry | cut -d ":" -f1)
		start=$(echo $entry | cut -d ":" -f2)
		size=$(echo $entry | cut -d ":" -f3)

		if [[ "$user" == "$subid_user" ]] && [ "$size" -ge "$subid_size" ]; then
			return
		fi
	done

	# Sort subid entries by start range
	declare -a sorted_subids
	if [ ${#subid_entries[@]} -gt 0 ]; then
		readarray -t sorted_subids < <(echo "${subid_entries[@]}" | tr " " "\n" | tr ":" " " | sort -n -k 2)
	fi

	# allocate a range of subid_alloc_range size
	hole_start=$subid_min

	for entry in "${sorted_subids[@]}"; do
		start=$(echo $entry | cut -d " " -f2)
		size=$(echo $entry | cut -d " " -f3)

		hole_end=$start

		if [ $hole_end -ge $hole_start ] && [ $((hole_end - hole_start)) -ge $subid_size ]; then
			echo "$subid_user:$hole_start:$subid_size" >>$subid_file
			return
		fi

		hole_start=$((start + size))
	done

	hole_end=$subid_max
	if [ $((hole_end - hole_start)) -lt $subid_size ]; then
		echo "failed to allocate $subid_size sub ids in range $subid_min:$subid_max"
		return
	else
		echo "$subid_user:$hole_start:$subid_size" >>$subid_file
		return
	fi
}

function config_crio_for_sysbox() {
	echo "Adding Sysbox to CRI-O config ..."

	if [ ! -f ${host_crio_conf_file_backup} ]; then
		cp ${host_crio_conf_file} ${host_crio_conf_file_backup}
	fi

	# overlayfs with metacopy=on improves startup time of CRI-O rootless containers significantly
	if ! dasel -n get string -f "${host_crio_conf_file}" -p toml -s 'crio.storage_option' | grep -q "metacopy=on"; then
		dasel put string -f "${host_crio_conf_file}" -p toml -m 'crio.storage_driver' "overlay"
		dasel put string -f "${host_crio_conf_file}" -p toml -m 'crio.storage_option.[]' "overlay.mountopt=metacopy=on"
	fi

	# Add sysbox-runc and its monitoring-path.
	dasel put object -f "${host_crio_conf_file}" -p toml -t string -t string -t string "crio.runtime.runtimes.sysbox-runc" \
		"runtime_path=/usr/bin/sysbox-runc" "runtime_type=oci" "monitor_path=/usr/local/bin/crio-conmon"

	# Add sysbox-runc's allowed annotations.
	dasel put string -f "${host_crio_conf_file}" -p toml "crio.runtime.runtimes.sysbox-runc.allowed_annotations.[0]" \
		"io.kubernetes.cri-o.userns-mode"

	# In Flatcar's case we must further adjust crio config.
	if host_flatcar_distro; then
		sed -i 's@/usr/bin/sysbox-runc@/opt/bin/sysbox-runc@' ${host_crio_conf_file}
	fi
}

function unconfig_crio_for_sysbox() {
	echo "Removing Sysbox from CRI-O config ..."

	# Note: dasel does not yet have a proper delete command, so we need the "sed" below.
	dasel put document -f "${host_crio_conf_file}" -p toml '.crio.runtime.runtimes.sysbox-runc' ''
	sed -i "s/\[crio.runtime.runtimes.sysbox-runc\]//g" "${host_crio_conf_file}"
}

#
# Containerd Configuration Functions
#

function set_host_containerd_conf_file() {
	if [ -n "${host_containerd_conf_file}" ]; then
		return 0
	fi

	# The containerd config file location differs across distributions:
	#
	#  - RKE2: /var/lib/rancher/rke2/agent/etc/containerd (issue #1000).
	#  - k3s: /var/lib/rancher/k3s/agent/etc/containerd (k3s bundles
	#    containerd 2.x, so the version 3 config path applies; note k3s
	#    regenerates config.toml from config.toml.tmpl on startup).
	#  - everything else (e.g., kubeadm): /etc/containerd.
	if [ -f "${host_var_lib}/rancher/rke2/agent/etc/containerd/config.toml" ]; then
		host_containerd_conf_file="${host_var_lib}/rancher/rke2/agent/etc/containerd/config.toml"
	elif [ -f "${host_var_lib}/rancher/k3s/agent/etc/containerd/config.toml" ]; then
		host_containerd_conf_file="${host_var_lib}/rancher/k3s/agent/etc/containerd/config.toml"
	else
		host_containerd_conf_file="${host_etc}/containerd/config.toml"
	fi
	host_containerd_conf_file_backup="${host_containerd_conf_file}.orig"
}

function get_containerd_config_version() {
	# The containerd config version (the top-level 'version' key). Configs
	# without an explicit version behave as version 2. Anchor the match at
	# the top level: a 'version' key nested inside a table (e.g., a plugin's
	# own config) must not be mistaken for the config version.
	local version
	version=$(sed -nE 's/^version[[:space:]]*=[[:space:]]*([0-9]+).*/\1/p' \
		"${host_containerd_conf_file}" | head -1)
	echo "${version:-2}"
}

# Echo the path of the containerd config template that the RKE2/k3s service
# actually applies when it regenerates the config on restart, based on the
# config file and the templates present next to it.
#
# k3s (and RKE2 1.33+ on containerd 2.x) ships two template schemes:
#
#   - config.toml.tmpl:    the legacy template; when it is the only template
#                          present, the service renders a version 2 config
#                          from it (and writes a "Use config.toml.tmpl
#                          instead" header into the generated config).
#   - config-v3.toml.tmpl: the version 3 template (containerd 2.x); when it
#                          is present, the service renders a version 3 config
#                          from it.
#
# Verified on k3s v1.37.4: when both templates are present the service
# applies config-v3.toml.tmpl and ignores config.toml.tmpl (regardless of
# file creation order), and the generated config carries a "Use
# config-v3.toml.tmpl instead" header. So config-v3.toml.tmpl takes
# precedence when both are present.
#
# Operator rule (k3s v1.37 / RKE2 1.33+ with a version 3 config): create
# config-v3.toml.tmpl (e.g., containing '{{ template "base" . }}') so the
# sysbox-runc registration survives restarts; creating config.toml.tmpl
# instead switches the service to a version 2 config. When both templates
# exist the service applies config-v3.toml.tmpl.
#
# The returned path may not exist (the caller then warns about ephemeral
# registration); it is never created here, since creating config.toml.tmpl on
# a version 3 host would make the service downgrade the config to version 2.
function get_containerd_conf_template() {
	local dir
	dir=$(dirname "${host_containerd_conf_file}")
	local v2_tmpl="${dir}/config.toml.tmpl"
	local v3_tmpl="${dir}/config-v3.toml.tmpl"

	# Check the header k3s writes into the generated config first: it names
	# the template the service applied. A version 3 config (or a config whose
	# header points at config-v3.toml.tmpl) always uses config-v3.toml.tmpl,
	# even when config.toml.tmpl is also present.
	if grep -q "Use config-v3.toml.tmpl instead" "${host_containerd_conf_file}" 2>/dev/null; then
		echo "${v3_tmpl}"
		return
	fi

	# config-v3.toml.tmpl present: the service applies it. When
	# config.toml.tmpl is also present it is ignored (verified on k3s
	# v1.37.4, regardless of file creation order) -- including while the
	# current config is still a version 2 config generated from
	# config.toml.tmpl before config-v3.toml.tmpl appeared.
	if [ -f "${v3_tmpl}" ]; then
		echo "${v3_tmpl}"
		return
	fi

	# Only config.toml.tmpl present: the service renders a version 2 config
	# from it.
	if [ -f "${v2_tmpl}" ]; then
		echo "${v2_tmpl}"
		return
	fi

	# No templates: a version 3 config (or a config whose header mentions
	# config-v3.toml.tmpl) uses the version 3 template path; default to the
	# legacy template path.
	local version
	version=$(get_containerd_config_version)
	if [ "${version}" == "3" ] ||
		grep -q "config-v3.toml.tmpl" "${host_containerd_conf_file}" 2>/dev/null; then
		echo "${v3_tmpl}"
		return
	fi

	echo "${v2_tmpl}"
}

function drop_empty_containerd_tables() {
	# dasel's delete leaves the (now empty) table headers behind; drop empty
	# table headers under the given key chain (e.g., the version 2 CRI
	# section), repeatedly so that parent tables that become empty are also
	# dropped.
	local pattern="$1"
	local tmp="${host_containerd_conf_file}.tmp"

	awk -v pattern="$pattern" '
	{ line[NR] = $0; kept[NR] = 1 }
	END {
		for (iter = 0; iter < 10; iter++) {
			changed = 0
			for (i = 1; i <= NR; i++) {
				if (!kept[i]) continue
				if (line[i] ~ /^[[:space:]]*\[.*\][[:space:]]*$/ && index(line[i], pattern)) {
					empty = 1
					for (j = i + 1; j <= NR; j++) {
						if (!kept[j]) continue
						if (line[j] ~ /^[[:space:]]*\[.*\][[:space:]]*$/) break
						if (line[j] !~ /^[[:space:]]*$/) { empty = 0; break }
					}
					if (empty) { kept[i] = 0; changed = 1 }
				}
			}
			if (!changed) break
		}
		for (i = 1; i <= NR; i++) if (kept[i]) print line[i]
	}' "${host_containerd_conf_file}" >"$tmp" && mv "$tmp" "${host_containerd_conf_file}"
}

function remove_containerd_sysbox_runc_v2_section() {
	# Remove a sysbox-runc entry left in the version 2 section of a
	# version 3 config, along with the (now empty) tables around it
	# (issue #1068).
	if grep -Eq '^[[:space:]]*\[.*io\.containerd\.grpc\.v1\.cri.*runtimes\.sysbox-runc' "${host_containerd_conf_file}"; then
		dasel delete -f "${host_containerd_conf_file}" -p toml \
			-s "plugins.io\.containerd\.grpc\.v1\.cri.containerd.runtimes.sysbox-runc" || true
		drop_empty_containerd_tables "io.containerd.grpc.v1.cri"
		echo "Removed stale sysbox-runc entry from the version 2 section ..."
	fi
}

# sysbox-runc binary path, adjusted for distributions with a read-only /usr
# (Flatcar).
function get_sysbox_runc_path() {
	local path="/usr/bin/sysbox-runc"
	if host_flatcar_distro; then
		path="/opt/bin/sysbox-runc"
	fi
	echo "${path}"
}

# Echo the SystemdCgroup option ("true"/"false") of the default CRI runtime
# in the containerd config, for the given (dasel-escaped) CRI plugin prefix
# up to and including the ".containerd" table. The default runtime is 'runc'
# unless configured otherwise, and its SystemdCgroup option defaults to
# false, like containerd does (issue #1068).
function get_default_runtime_systemd_cgroup() {
	local cri_prefix="$1"

	local default_runtime_name
	default_runtime_name=$(dasel -n get string -f "${host_containerd_conf_file}" -p toml \
		-s "${cri_prefix}.default_runtime_name" 2>/dev/null || true)
	if [ -z "${default_runtime_name}" ] || [ "${default_runtime_name}" == "null" ]; then
		default_runtime_name="runc"
	fi

	local systemd_cgroup
	systemd_cgroup=$(dasel -n get bool -f "${host_containerd_conf_file}" -p toml \
		-s "${cri_prefix}.runtimes.${default_runtime_name}.options.SystemdCgroup" 2>/dev/null || true)
	if [ "${systemd_cgroup}" != "true" ]; then
		systemd_cgroup="false"
	fi

	echo "${systemd_cgroup}"
}

# On RKE2/k3s the containerd config file is regenerated from a template in
# the same directory on every start of the rke2-agent/k3s/k3s-agent service
# (issue #1000): a config.toml-only edit is ephemeral and doesn't survive a
# restart. Append the sysbox-runc runtime section to the template the service
# actually applies (see get_containerd_conf_template), so the generated config
# carries it too.
#
# The template is a Go template; appending a standalone TOML table at the end
# of the file is safe as long as the template doesn't end inside an unclosed
# template action (rare), and a backup of the original template is kept
# (<template>.sysbox-bak, so the backup is named per template). A marked block
# is appended (see the marker comment), so cleanup can remove exactly what was
# added.
#
# The section appended matches the config version the template generates:
# config-v3.toml.tmpl yields a version 3 config (version 3 CRI section),
# config.toml.tmpl yields a version 2 config (version 2 CRI section).
#
# This is a no-op on hosts whose config file is not template-managed (e.g.,
# kubeadm/containerd with /etc/containerd). Return status: 0 if the template
# carries the sysbox-runc section (already, or appended now), 1 if it is an
# RKE2/k3s host but the applicable template is missing or couldn't be patched.
# The template is never created here: on a version 3 k3s host, creating
# config.toml.tmpl would make the service downgrade the config to version 2.
function patch_containerd_conf_template() {
	# Only relevant where the config file is template-managed.
	case "${host_containerd_conf_file}" in
	*/rancher/rke2/*|*/rancher/k3s/*)
		;;
	*)
		return 0
		;;
	esac

	local tmpl
	tmpl=$(get_containerd_conf_template)

	if [ ! -f "${tmpl}" ]; then
		echo "WARNING: ${tmpl} not found; on RKE2/k3s the runtime registration in ${host_containerd_conf_file} is ephemeral and will be lost when the service regenerates it" >&2
		echo "WARNING: to make the registration survive restarts, create the applicable template (${tmpl##*/}) next to the config file and re-run; sysbox-deploy-k8s does not create it (creating config.toml.tmpl on a version 3 host downgrades the config to version 2)" >&2
		return 1
	fi

	if grep -q "sysbox-runc" "${tmpl}"; then
		echo "sysbox-runc runtime already present in ${tmpl}"
		return 0
	fi

	# Append the section matching the config version this template generates:
	# config-v3.toml.tmpl -> version 3, config.toml.tmpl -> version 2.
	local config_version
	case "${tmpl}" in
	*config-v3.toml.tmpl)
		config_version="3"
		;;
	*)
		config_version="2"
		;;
	esac

	local toml_prefix
	local cri_prefix
	if [ "${config_version}" == "3" ]; then
		toml_prefix='plugins."io.containerd.cri.v1.runtime".containerd'
		cri_prefix="plugins.io\.containerd\.cri\.v1\.runtime"
	else
		toml_prefix='plugins."io.containerd.grpc.v1.cri".containerd'
		cri_prefix="plugins.io\.containerd\.grpc\.v1\.cri"
	fi

	local sysbox_runc_path
	sysbox_runc_path=$(get_sysbox_runc_path)

	local systemd_cgroup
	systemd_cgroup=$(get_default_runtime_systemd_cgroup "${cri_prefix}.containerd")

	# Keep a backup of the original template before appending.
	if [ ! -f "${tmpl}.sysbox-bak" ]; then
		cp "${tmpl}" "${tmpl}.sysbox-bak"
	fi

	{
		echo ""
		echo "# MARKER: sysbox-runc runtime section appended by sysbox-deploy-k8s (issue #1000); sysbox cleanup removes this block."
		echo "[${toml_prefix}.runtimes.sysbox-runc]"
		echo "  runtime_type = \"io.containerd.runc.v2\""
		echo ""
		echo "  [${toml_prefix}.runtimes.sysbox-runc.options]"
		echo "    BinaryName = \"${sysbox_runc_path}\""
		echo "    SystemdCgroup = ${systemd_cgroup}"
	} >>"${tmpl}"

	echo "Appended sysbox-runc runtime section to ${tmpl} ..."
	return 0
}

# Remove the sysbox-runc block appended to an RKE2/k3s containerd config
# template by patch_containerd_conf_template() (marked block: marker comment
# through end of file), so the runtime doesn't come back when the service
# regenerates the config on cleanup. Both template schemes are checked
# (config.toml.tmpl and config-v3.toml.tmpl), so a block appended to either is
# removed even if the applicable template changed since. Returns 0 if a marked
# block was removed, 1 otherwise (no template, or no block appended by sysbox
# -- e.g., a user-maintained section is left alone).
function remove_containerd_sysbox_runc_tmpl_section() {
	local marker="MARKER: sysbox-runc runtime section appended by sysbox-deploy-k8s"
	local dir
	dir=$(dirname "${host_containerd_conf_file}")

	local removed="false"
	local tmpl
	for tmpl in "${dir}/config.toml.tmpl" "${dir}/config-v3.toml.tmpl"; do
		if [ ! -f "${tmpl}" ] || ! grep -q "${marker}" "${tmpl}"; then
			continue
		fi

		# Note: content a user may have appended after the marked block would
		# be removed as well (the block is expected to run to the end of the
		# file).
		local marker_line
		marker_line=$(grep -n "${marker}" "${tmpl}" | head -1 | cut -d: -f1)
		if head -n "$((marker_line - 1))" "${tmpl}" >"${tmpl}.tmp"; then
			mv "${tmpl}.tmp" "${tmpl}"
			echo "Removed sysbox-runc runtime section from ${tmpl} ..."
			removed="true"
		else
			rm -f "${tmpl}.tmp"
			echo "WARNING: failed to remove the sysbox-runc section from ${tmpl}" >&2
		fi
	done

	if [ "${removed}" == "true" ]; then
		return 0
	fi
	return 1
}

# Echo the name of the k3s/rke2 service that manages containerd on this node
# (for user-facing messages), or a generic hint if none is detected active.
function get_k8s_service_name() {
	local svc
	for svc in k3s-agent k3s rke2-agent rke2; do
		if systemctl is-active --quiet "${svc}"; then
			echo "${svc}"
			return
		fi
	done
	echo "k3s/rke2-agent"
}

# Configure containerd for the sysbox-runc runtime.
#
# Return status:
#   0: sysbox-runc is configured in the config file and containerd was
#      restarted, so the runtime handler should show up at the kubelet.
#   1: the containerd config file was not found; nothing was configured.
#   3: the config file was updated, but containerd could not be restarted for
#      a reason other than RKE2/k3s service management. The runtime will only
#      be registered when containerd restarts: callers must not wait for the
#      runtime handler in this case.
#   4: the config file was updated on an RKE2/k3s node, where containerd is
#      managed by the k3s/rke2(-agent) service (there is no containerd.service).
#      The runtime is registered only after that service is restarted;
#      sysbox-deploy-k8s doesn't restart it (that would take down this
#      daemonset), so callers must not wait for the runtime handler and should
#      tell the operator to restart the service.
function config_containerd_for_sysbox() {
	echo "Adding Sysbox to containerd config ..."

	set_host_containerd_conf_file

	if [ ! -f "${host_containerd_conf_file}" ]; then
		echo "WARNING: containerd config file ${host_containerd_conf_file} not found; cannot configure sysbox-runc" >&2
		return 1
	fi

	# Backup the original containerd config if not already backed up
	if [ ! -f "${host_containerd_conf_file_backup}" ]; then
		cp "${host_containerd_conf_file}" "${host_containerd_conf_file_backup}"
	fi

	# Determine the config version: containerd 2.x defaults to config
	# version 3, which moved the CRI runtimes to a different config section
	# (issue #1068).
	local config_version
	config_version=$(get_containerd_config_version)

	# The CRI plugin config section containerd reads for this version.
	local cri_prefix
	if [ "${config_version}" == "3" ]; then
		cri_prefix="plugins.io\.containerd\.cri\.v1\.runtime"
	else
		cri_prefix="plugins.io\.containerd\.grpc\.v1\.cri"
	fi

	# Determine the correct sysbox-runc path
	local sysbox_runc_path
	sysbox_runc_path=$(get_sysbox_runc_path)

	# Check whether the runtime is configured in the section containerd
	# actually reads. A stale entry in the other section doesn't count, so
	# nodes set up by earlier installer versions get repaired (issue #1068).
	local runtime_type
	runtime_type=$(dasel -n get string -f "${host_containerd_conf_file}" -p toml \
		-s "${cri_prefix}.containerd.runtimes.sysbox-runc.runtime_type" 2>/dev/null || true)

	if [ -n "${runtime_type}" ] && [ "${runtime_type}" != "null" ]; then
		echo "sysbox-runc runtime already configured in containerd config"
	else
		echo "Configuring sysbox-runc runtime in containerd config ..."

		# Copy SystemdCgroup from the default runtime so that sysbox-runc
		# uses the same cgroup driver as the kubelet (issue #1068).
		local systemd_cgroup
		systemd_cgroup=$(get_default_runtime_systemd_cgroup "${cri_prefix}.containerd")

		# Set the runtime_type
		dasel put string -f "${host_containerd_conf_file}" -p toml \
			-s "${cri_prefix}.containerd.runtimes.sysbox-runc.runtime_type" \
			-v "io.containerd.runc.v2"

		# Set BinaryName option
		dasel put string -f "${host_containerd_conf_file}" -p toml \
			-s "${cri_prefix}.containerd.runtimes.sysbox-runc.options.BinaryName" \
			-v "${sysbox_runc_path}"

		# Set SystemdCgroup option
		dasel put bool -f "${host_containerd_conf_file}" -p toml \
			-s "${cri_prefix}.containerd.runtimes.sysbox-runc.options.SystemdCgroup" \
			-v "${systemd_cgroup}"
	fi

	# On a version 3 config, drop a stale sysbox-runc entry left in the
	# version 2 section by an earlier installer version (issue #1068).
	if [ "${config_version}" == "3" ]; then
		remove_containerd_sysbox_runc_v2_section
	fi

	# On RKE2/k3s the config file is regenerated from config.toml.tmpl on
	# every service start (issue #1000): make the registration survive the
	# restart by appending it to the template as well. The config.toml edit
	# above stays -- it's what containerd reads until the next regeneration.
	patch_containerd_conf_template || true

	echo "Restarting containerd to apply changes ..."
	if ! systemctl restart containerd; then
		# On RKE2/k3s there is no containerd.service: containerd runs under
		# the k3s/rke2(-agent) service. Restarting that service from here
		# would take down this daemonset (and the node's runtime) mid-install,
		# so don't: report the config as written-but-not-applied and leave the
		# restart to the operator (status 4). Callers must not wait for a
		# runtime handler that can't show up until then.
		case "${host_containerd_conf_file}" in
		*/rancher/rke2/*|*/rancher/k3s/*)
			local svc
			svc=$(get_k8s_service_name)
			echo "WARNING: failed to restart containerd; on RKE2/k3s containerd is managed by the k3s/rke2 service" >&2
			echo "WARNING: restart the ${svc} service (or the node) to register the sysbox-runc runtime; sysbox-deploy-k8s does not restart it automatically to avoid taking down this daemonset" >&2
			return 4
			;;
		esac
		echo "WARNING: failed to restart containerd; the config change takes effect on the next containerd restart" >&2
		return 3
	fi

	return 0
}

function unconfig_containerd_for_sysbox() {
	echo "Removing Sysbox from containerd config ..."

	set_host_containerd_conf_file

	if [ ! -f "${host_containerd_conf_file}" ]; then
		echo "sysbox-runc runtime not found in containerd config"
		return 0
	fi

	local removed="false"

	# The runtime can be in either the version 2 or the version 3 section
	# (issue #1068); remove it from whichever it's in.
	if grep -Eq '^[[:space:]]*\[.*io\.containerd\.grpc\.v1\.cri.*runtimes\.sysbox-runc' "${host_containerd_conf_file}"; then
		echo "Removing sysbox-runc runtime configuration from the version 2 section ..."
		dasel delete -f "${host_containerd_conf_file}" -p toml \
			-s "plugins.io\.containerd\.grpc\.v1\.cri.containerd.runtimes.sysbox-runc"
		drop_empty_containerd_tables "io.containerd.grpc.v1.cri"
		removed="true"
	fi

	if grep -Eq '^[[:space:]]*\[.*io\.containerd\.cri\.v1\.runtime.*runtimes\.sysbox-runc' "${host_containerd_conf_file}"; then
		echo "Removing sysbox-runc runtime configuration from the version 3 section ..."
		dasel delete -f "${host_containerd_conf_file}" -p toml \
			-s "plugins.io\.containerd\.cri\.v1\.runtime.containerd.runtimes.sysbox-runc"
		drop_empty_containerd_tables "io.containerd.cri.v1.runtime"
		removed="true"
	fi

	# On RKE2/k3s also remove the template block appended at configure time,
	# so the runtime doesn't come back when the service regenerates the
	# config (issue #1000).
	if remove_containerd_sysbox_runc_tmpl_section; then
		removed="true"
	fi

	if [ "${removed}" == "true" ]; then
		echo "Restarting containerd to apply changes ..."
		if ! systemctl restart containerd; then
			echo "WARNING: failed to restart containerd; the config change takes effect on the next containerd restart" >&2
		fi
	else
		echo "sysbox-runc runtime not found in containerd config"
	fi
}

function wait_for_sysbox_runtime_handler() {
	# Wait until the kubelet reports the sysbox-runc runtime handler, so
	# that the node isn't untainted before sysbox pods can actually be
	# scheduled with the runtime (issue #1068).
	local timeout=${SYSBOX_RUNTIME_HANDLER_TIMEOUT:-180}
	local interval=5
	local elapsed=0
	local last_err=""

	while true; do
		local handlers
		local rc=0
		handlers=$(kubectl get node "$NODE_NAME" -o jsonpath='{.status.runtimeHandlers[*].name}' 2>&1) || rc=$?

		if [ "${rc}" -ne 0 ]; then
			# Distinguish a kubectl failure (e.g., missing RBAC or an
			# unreachable API server) from an empty answer: keep waiting,
			# but surface the error so the logs carry diagnostics instead
			# of dying with a bare timeout.
			last_err="${handlers}"
			echo "WARNING: kubectl get node failed (rc=${rc}): ${handlers}" >&2
		elif echo "$handlers" | tr ' ' '\n' | grep -qx "sysbox-runc"; then
			echo "Kubelet reports the sysbox-runc runtime handler."
			return 0
		fi

		if [ "${elapsed}" -ge "${timeout}" ]; then
			if [ -n "${last_err}" ]; then
				echo "ERROR: timed out waiting for the kubelet to report the sysbox-runc runtime handler; last kubectl error: ${last_err}" >&2
			else
				echo "ERROR: timed out waiting for the kubelet to report the sysbox-runc runtime handler" >&2
			fi
			return 1
		fi

		sleep "${interval}"
		elapsed=$((elapsed + interval))
	done
}

#
# General Helper Functions
#

function die() {
	msg="$*"
	echo "ERROR: $msg" >&2
	exit 1
}

function print_usage() {
	echo "Usage: $0 [ce|ee] [install|cleanup]"
}

function get_k8s_version() {
	local version=$(kubectl get node $NODE_NAME -o jsonpath='{.status.nodeInfo.kubeletVersion}' | awk -F "." '{print $1 "." $2}')

	if [ "$?" -ne 0 ]; then
		die "invalid Kubernetes version"
	fi

	echo "$version"
}

function get_container_runtime() {
	local runtime=$(kubectl get node $NODE_NAME -o jsonpath='{.status.nodeInfo.containerRuntimeVersion}')

	if [ "$?" -ne 0 ]; then
		die "invalid node name"
	fi
	if echo "$runtime" | grep -qE 'containerd.*-k3s'; then
		if systemctl is-active --quiet k3s-agent; then
			echo "k3s-agent"
		else
			echo "k3s"
		fi
	else
		echo "$runtime" | awk -F '[:]' '{print $1}'
	fi
}

function get_host_distro() {
	local distro_name=$(grep -w "^ID" "$host_os_release" | cut -d "=" -f2)
	local version_id=$(grep -w "^VERSION_ID" "$host_os_release" | cut -d "=" -f2 | tr -d '"')
	echo "${distro_name}-${version_id}"
}

function get_sys_arch() {
	local uname_m=$(uname -m)

	if [[ "$uname_m" == "x86_64" ]]; then
		sys_arch=amd64
	elif [[ "$uname_m" == "aarch64" ]]; then
		sys_arch=arm64
	elif [[ "$uname_m" == "arm" ]]; then
		sys_arch=armhf
	elif [[ "$uname_m" == "armel" ]]; then
		sys_arch=armel
	fi

	echo "${sys_arch}"
}

function host_flatcar_distro() {
	local distro=$(get_host_distro)
	echo $distro | grep -q "flatcar"
}

function get_host_kernel() {
	uname -r
}

function is_supported_distro() {

	local distro=$os_distro_release

	if [[ "$distro" == "ubuntu-24.04" ]] ||
		[[ "$distro" == "ubuntu-22.04" ]] ||
		[[ "$distro" == "ubuntu-21.10" ]] ||
		[[ "$distro" == "ubuntu-20.04" ]] ||
		[[ "$distro" == "ubuntu-18.04" ]] ||
		[[ "$distro" =~ "debian" ]] ||
		[[ "$distro" =~ "flatcar" ]]; then
		return
	fi

	false
}

function is_supported_kernel() {

	local kversion=$(echo $os_kernel_release | cut -d "." -f1-2)

	# Ubuntu distro is supported starting with kernel 5.3+.
	if [[ "$os_distro_release" =~ "ubuntu" ]]; then
		if semver_lt $kversion 5.3; then
			echo "Unsupported kernel version $kversion for Ubuntu distribution (< 5.3)."
			return 1
		fi

		return 0
	fi

	# For all other distros, Sysbox requires 5.5+.
	if semver_lt $kversion 5.5; then
		echo "Unsupported kernel version $kversion for $os_distro_release distribution (< 5.5)."
		return 1
	fi

	return 0
}

function is_supported_arch() {
	if [[ "$sys_arch" == "amd64" ]] || [[ "$sys_arch" == "arm64" ]]; then
		return
	fi

	false
}

function is_supported_k8s_version() {

	local ver=$k8s_version

	if [[ "$ver" == "v1.32" ]] ||
		[[ "$ver" == "v1.33" ]] ||
		[[ "$ver" == "v1.34" ]] ||
		[[ "$ver" == "v1.35" ]] ||
		[[ "$ver" == "v1.36" ]] ||
		[[ "$ver" == "v1.37" ]] ; then
		return
	fi

	if [[ "$ver" == "v1.19" ]] ||
		[[ "$ver" == "v1.20" ]] ||
		[[ "$ver" == "v1.21" ]] ||
		[[ "$ver" == "v1.22" ]] ||
		[[ "$ver" == "v1.23" ]] ||
		[[ "$ver" == "v1.24" ]] ||
		[[ "$ver" == "v1.25" ]] ||
		[[ "$ver" == "v1.26" ]] ||
		[[ "$ver" == "v1.27" ]] ||
		[[ "$ver" == "v1.28" ]] ||
		[[ "$ver" == "v1.29" ]] ||
		[[ "$ver" == "v1.30" ]] ||
		[[ "$ver" == "v1.31" ]] ; then
		echo "Unsupported kubernetes version: $ver (EOL release)."
	fi

	false
}

function is_kernel_upgraded() {
	local cur_kernel=$os_kernel_release

	if [ ! -f ${host_var_lib_sysbox_deploy_k8s}/os_kernel_release ]; then
		false
		return
	fi

	local prev_kernel=$(cat ${host_var_lib_sysbox_deploy_k8s}/os_kernel_release)
	if [[ ${cur_kernel} == ${prev_kernel} ]]; then
		false
		return
	fi

	true
}

function is_sysbox_upgraded() {
	# If Sysbox hasn't been installed yet, then there's no upgrade needed.
	if [ ! -f ${host_var_lib_sysbox_deploy_k8s}/sysbox_installed ]; then
		false
		return
	fi

	# If the sysbox version file does not exist, then we must be dealing with an
	# old Sysbox version (<v0.6.3-0), which did not have this file. In this case
	# proceed with the upgrade.
	if [ ! -f ${host_var_lib_sysbox_deploy_k8s}/sysbox_installed_version ]; then
		echo "No previous Sysbox version records found, proceed to upgrade to Sysbox ${sysbox_version} release."
		true
		return
	fi

	# Upgrade if Sysbox's new and current versions don't match.
	local sysbox_installed_version=$(cat ${host_var_lib_sysbox_deploy_k8s}/sysbox_installed_version)
	if [[ "${sysbox_version}" != "${sysbox_installed_version}" ]]; then
		echo "Mismatch found between the existing (${sysbox_installed_version}) and the new (${sysbox_version} Sysbox versions. Upgrade to the new one."
		true
		return
	fi

	false
}

# Check if the sysbox operational config has changed.
function is_sysbox_config_changed() {
	local sysbox_mgr_config=""
	local sysbox_fs_config=""
	local sysbox_sysctl_config=""
	local sysbox_mod_config=""

	# Check if there are sysbox config changes.

	if [ -f ${host_var_lib_sysbox_deploy_k8s}/sysbox_mgr_config ]; then
		sysbox_mgr_config=$(cat ${host_var_lib_sysbox_deploy_k8s}/sysbox_mgr_config)
	fi
	if [ -f ${host_var_lib_sysbox_deploy_k8s}/sysbox_fs_config ]; then
		sysbox_fs_config=$(cat ${host_var_lib_sysbox_deploy_k8s}/sysbox_fs_config)
	fi

	if [ "$sysbox_mgr_config" != "$SYSBOX_MGR_CONFIG" ] || [ "$sysbox_fs_config" != "$SYSBOX_FS_CONFIG" ]; then
		echo "Sysbox operational settings have changed -- sysbox-mgr: ${SYSBOX_MGR_CONFIG}, sysbox-fs: ${SYSBOX_FS_CONFIG}"
		return 0
	fi

	# Check if there are sysbox-env config changes.

	if [ -f ${host_sysctl}/99-sysbox-sysctl.conf ]; then
		sysbox_sysctl_config=$(cat ${host_sysctl}/99-sysbox-sysctl.conf)
	fi
	if [ -f ${host_lib_mod}/50-sysbox-mod.conf ]; then
		sysbox_mod_config=$(cat ${host_lib_mod}/50-sysbox-mod.conf)
	fi

	if [ "$sysbox_sysctl_config" != "$(cat ${sysbox_artifacts}/systemd/99-sysbox-sysctl.conf)" ] || \
		[ "$sysbox_mod_config" != "$(cat ${sysbox_artifacts}/systemd/50-sysbox-mod.conf)" ]; then
		echo "Sysbox env settings have changed."
		return 0
	fi

	return 1
}

function add_label_to_node() {
	local label=$1
	echo "Adding K8s label \"$label\" to node ..."
	kubectl label node "$NODE_NAME" --overwrite "${label}"
}

function rm_label_from_node() {
	local label=$1
	echo "Removing K8s label \"$label\" from node ..."
	kubectl label node "$NODE_NAME" "${label}-"
}

function add_taint_to_node() {
	local taint=$1
	echo "Adding K8s taint \"$taint\" to node ..."
	kubectl taint nodes "$NODE_NAME" "$taint" --overwrite=true
}

function rm_taint_from_node() {
	taint=$1
	echo "Removing K8s taint \"$taint\" from node ..."
	kubectl taint nodes "$NODE_NAME" "$taint"-
}

function is_containerd_with_userns() {

	# containerd 2.0 introduces support for user-namespaces, but versions 2.0.1
	# through 2.0.4 have a bug that prevents user-namespaced pods with alternative
	# runtimes (like Sysbox) from working properly. The bug causes the pod sandbox
	# to use the alternative runtime, but containers within the sandbox still use
	# the default runc runtime.

	local runtime_version=$(kubectl get node $NODE_NAME -o jsonpath='{.status.nodeInfo.containerRuntimeVersion}')

	# Check if it's containerd
	if ! echo "$runtime_version" | grep -q "containerd://"; then
		return 1
	fi

	# Extract version number (e.g., "containerd://2.0.4" -> "2.0.4")
	local version=$(echo "$runtime_version" | sed 's/containerd:\/\///')

	echo "Detected containerd version $version."

	# Check if version >= 2.0.0
	version_compare "$version" "2.0.0"
	local cmp_result=$?
	if [[ ! $cmp_result =~ ^[01]$ ]]; then
		echo "containerd version $version does not support user-namespaces (requires >= 2.0.0)."
		return 1
	fi

	# Exclude buggy versions 2.0.1 through 2.0.4 (inclusive)
	version_compare "$version" "2.0.1"
	local cmp_ge_201=$?
	version_compare "2.0.4" "$version"
	local cmp_204_ge=$?

	if [[ $cmp_ge_201 =~ ^[01]$ ]] && [[ $cmp_204_ge =~ ^[01]$ ]]; then
		echo "containerd version $version does not support user-namespaces with alternative runtimes (buggy versions 2.0.1 -> 2.0.4)."
		return 1
	fi

	return 0
}

function runtime_precheck() {
	do_crio_install="false"
	do_kubelet_use_crio="false"

	# env var SYSBOX_USE_CRIO=true|yes forces CRI-O installation
	# (may be set via ConfigMap for testing purposes).
	if [[ "${SYSBOX_USE_CRIO:-}" =~ ^([Tt][Rr][Uu][Ee]|[Yy][Ee][Ss])$ ]]; then
		if ! systemctl is-active --quiet crio; then
			do_crio_install="true"
			do_kubelet_use_crio="true"
			echo "Will install CRI-O as container runtime for Sysbox (SYSBOX_USE_CRIO=${SYSBOX_USE_CRIO})."
		fi

	elif is_containerd_with_userns; then
		echo "Will use containerd as the container runtime for Sysbox (containerd version supports user-namespaces)."

	else
		if ! systemctl is-active --quiet crio; then
			do_crio_install="true"
			do_kubelet_use_crio="true"
			echo "Will install CRI-O as container runtime for Sysbox (containerd version does NOT support user-namespaces)."
		fi
	fi
}

function install_precheck() {

	# check if we need to install CRI-O or not
	runtime_precheck

	if systemctl is-active --quiet sysbox; then
		do_sysbox_install="false"
	fi

	if kubectl get node $NODE_NAME -o jsonpath='{.metadata.labels.sysbox-runtime}' | grep -q "installing"; then
		sysbox_install_in_progress="true"
	fi

	# Update sysbox binaries and dependencies if kernel, sysbox version, or sysbox config has changed.
	if is_kernel_upgraded || is_sysbox_upgraded || is_sysbox_config_changed; then
		do_sysbox_update="true"
	fi
}

# Compare two versions in SemVer format.
#
# Examples:  (1.0.1, 1.0.1) = 0
#            (1.0.1, 1.0.2) = 2
#            (1.0.1, 1.0.0) = 1
#            (1, 1.0) = 0
#            (3.0.4.10, 3.0.4.2) = 1
#            (5.0.0-22, 5.0.0-22) = 0
#            (5.0.0-22, 5.0.0-21) = 1
#            (5.0.0-21, 5.0.0-22) = 2
#
function version_compare() {

	if [[ $1 == $2 ]]; then
		return 0
	fi

	local IFS='.|-'
	local i ver1=($1) ver2=($2)

	# Fill empty fields in ver1 with zeros.
	for ((i = ${#ver1[@]}; i < ${#ver2[@]}; i++)); do
		ver1[i]=0
	done

	for ((i = 0; i < ${#ver1[@]}; i++)); do
		if [[ -z ${ver2[i]} ]]; then
			# Fill empty fields in ver2 with zeros.
			ver2[i]=0
		fi
		if ((10#${ver1[i]} > 10#${ver2[i]})); then
			return 1
		fi
		if ((10#${ver1[i]} < 10#${ver2[i]})); then
			return 2
		fi
	done

	return 0
}

# Compare semantic versions; takes two semantic version numbers of the form
# x.y.z (or x.y), and returns 0 if the first is less than the
# second, and 1 otherwise.
function semver_lt() {
	version_compare $1 $2
	if [ "$?" -eq "2" ]; then
		return 0
	else
		return 1
	fi
}

# Compare semantic versions; takes two semantic version numbers of the form
# x.y.z (or x.y), and returns 0 if the first is greater than or equal to the
# second, and 1 otherwise.
function semver_ge() {
	version_compare $1 $2
	if [ "$?" -ne "2" ]; then
		return 0
	else
		return 1
	fi
}

function do_edition_adjustments() {
	local edition_tag=$1

	# Set the Sysbox edition name being installed.
	if [[ ${edition_tag} == "ce" ]]; then
		sysbox_edition="Sysbox"
	elif [[ ${edition_tag} == "ee" ]]; then
		sysbox_edition="Sysbox-EE"
	else
		print_usage
		die "invalid sysbox edition value: $edition_tag"
	fi
}

# Function holds all the adjustments that need to be carried out to meet
# distro-specific requirements. For example, in Flatcar's case these special
# requirements are a consequence of its particular partition scheme (read-only
# /usr). For readability and maintainability purposes, we opted by placing this
# adjustment logic away from the natural location where each file component is
# utilized, so we must keep this point in mind if the files being edited here
# were to be modified prior to the invocation of this routine.
function do_distro_adjustments() {

	local distro=$(get_host_distro)
	if [[ ! ${distro} =~ "flatcar" ]]; then
		return
	fi

	# Ensure that Flatcar installation proceeds only in Sysbox-EE case.
	if [[ ${sysbox_edition} != "Sysbox-EE" ]]; then
		die "Flatcar OS distribution is only supported on Sysbox Enterprise-Edition. Exiting ..."
	fi

	# Adjust global vars.
	host_bin="/mnt/host/opt/bin"
	host_local_bin="/mnt/host/opt/local/bin"
	host_systemd="/mnt/host/etc/systemd/system"
	host_sysctl="/mnt/host/opt/lib/sysctl.d"
	host_lib_mod="/mnt/host/opt/lib/modules-load.d"

	# Ensure that required folders are already present.
	mkdir -p ${host_bin} ${host_local_bin} ${host_systemd} ${host_sysctl} ${host_lib_mod}

	# Adjust crio helper scripts and services.
	sed -i 's@/usr/local/bin/crio@/opt/local/bin/crio@g' ${crio_artifacts}/systemd/crio-installer.service
	sed -i '/Type=oneshot/a Environment=PATH=/opt/local/bin:/sbin:/bin:/usr/sbin:/usr/bin' ${crio_artifacts}/systemd/crio-removal.service
	sed -i 's@/usr/local/bin/crio@/opt/local/bin/crio@g' ${crio_artifacts}/systemd/crio-removal.service

	# Adjust kubelet helper scripts and services.
	sed -i '/^ExecStart=/ s@/usr/local/bin@/opt/local/bin@' ${crio_artifacts}/systemd/kubelet-config-helper.service
	sed -i '/^ExecStart=/ s@/usr/local/bin@/opt/local/bin@' ${crio_artifacts}/systemd/kubelet-unconfig-helper.service
	sed -i '/^crictl_bin/ s@/usr/local/bin@/opt/local/bin@' ${crio_artifacts}/scripts/kubelet-config-helper.sh
	sed -i '/^crictl_bin/ s@/usr/local/bin@/opt/local/bin@' ${crio_artifacts}/scripts/kubelet-unconfig-helper.sh

	# Adjust sysbox helper scripts and services.
	sed -i '/Type=notify/a Environment=PATH=/opt/bin:/sbin:/bin:/usr/sbin:/usr/bin' ${sysbox_artifacts}/systemd/sysbox-mgr.service
	sed -i '/^ExecStart=/ s@/usr/bin/sysbox-mgr@/opt/bin/sysbox-mgr@' ${sysbox_artifacts}/systemd/sysbox-mgr.service
	sed -i '/^ExecStart=/ s@/usr/bin/sysbox-fs@/opt/bin/sysbox-fs@' ${sysbox_artifacts}/systemd/sysbox-fs.service
	sed -i '/Type=notify/a Environment=PATH=/opt/bin:/sbin:/bin:/usr/sbin:/usr/bin' ${sysbox_artifacts}/systemd/sysbox-fs.service
	sed -i '/^ExecStart=/ s@/usr/bin@/opt/bin@g' ${sysbox_artifacts}/systemd/sysbox.service
	sed -i '/^ExecStart=/ s@/usr/local/bin@/opt/local/bin@g' ${sysbox_artifacts}/systemd/sysbox-installer-helper.service
	sed -i '/^ExecStart=/ s@/usr/local/bin@/opt/local/bin@g' ${sysbox_artifacts}/systemd/sysbox-removal-helper.service

	# Sysctl adjustments.
	sed -i '/^kernel.unprivileged_userns_clone/ s/^#*/# /' ${sysbox_artifacts}/systemd/99-sysbox-sysctl.conf
}

# determines if running on a GKE cluster by checking metadata endpoint
function check_is_gke() {
	# GKE nodes will respond with an HTTP 200 for this URL and Metadata-Flavor header.
	# Other clouds, URLs, etc. will throw a 404 error. If curl cannot connect the code will be 000.
	is_cluster=$(curl -s -o /dev/null \
	 		-w "%{http_code}" \
	   		--connect-timeout 1 \
	     		-H "Metadata-Flavor: Google" \
	       		169.254.169.254/computeMetadata/v1/instance/attributes/cluster-name)
	if [ $is_cluster -ne 200 ]; then
		false
		return
	fi
	true
}

# Fixes an issue with crio network bridge on GKE not working.
# Also adds correct path to k8s binaries on GKE nodes in /home/kubernetes/bin
function config_crio_for_gke() {
	rm -rf ${host_etc}/cni/net.d/100-crio-bridge.conf
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.network.plugin_dirs.[]' "/opt/cni/bin/"
	dasel put string -f ${host_crio_conf_file} -p toml -m 'crio.network.plugin_dirs.[]' "/home/kubernetes/bin"
}

# Delete all sysbox pods in the node to ensure that the newly installed/updated sysbox runtime
# is used. This is needed because the sysbox pods are not automatically restarted when the sysbox
# runtime is updated, and these may not work correctly otherwise. Similarly, this routine is also
# needed after sysbox removal to ensure that the sysbox pods are not left running.
function delete_sysbox_pods() {

	# Turn off errexit in these steps as we don't want to interrupt the installation/update
	# process if any of the pods fail to be deleted for any reason.
	set +e

	echo "Deleting all the preexisting sysbox pods in the node..."
	kubectl get pod -A -o json | jq -r --arg node "$NODE_NAME" '.items[] |
        select(.spec.runtimeClassName=="sysbox-runc" and .spec.nodeName==$node) | "\(.metadata.name) \(.metadata.namespace)"' | \
        while read name namespace; do \
                echo "Deleting sysbox pod ${name} from namespace ${namespace}..."; \
                kubectl delete pod/${name} -n ${namespace} --grace-period=1; \
        done

	set -e
}

#
# Main Function
#

function main() {

	euid=$(id -u)
	if [[ $euid -ne 0 ]]; then
		die "This script must be run as root"
	fi

	os_distro_release=$(get_host_distro)
	if ! is_supported_distro; then
		echo "Warning: Sysbox is not officially supported on this host's distro ($os_distro_release)".
	fi

	os_kernel_release=$(get_host_kernel)
	if ! is_supported_kernel; then
		die "Sysbox is not supported on this host's kernel release ($os_kernel_release)".
	fi

	sys_arch=$(get_sys_arch)
	if ! is_supported_arch; then
		die "Sysbox is not supported on this platform architecture ($sys_arch)".
	fi

	k8s_version=$(get_k8s_version)
	if ! is_supported_k8s_version; then
		die "Sysbox is not supported on this Kubernetes version ($k8s_version)".
	fi

	k8s_runtime=$(get_container_runtime)
	if [[ $k8s_runtime == "" ]]; then
		die "Failed to detect K8s node runtime."
	elif [ "$k8s_runtime" == "cri-o" ]; then
		k8s_runtime="crio"
	fi

	k8s_taints=${SYSBOX_TAINT:-"sysbox-runtime=not-running:NoSchedule"}

	echo "Detected Kubernetes version $k8s_version"

	local edition_tag=${1:-}
	if [ -z "$edition_tag" ]; then
		print_usage
		die "invalid arguments"
	fi

	# Adjust env-vars associated to the Sysbox product edition being (un)installed.
	do_edition_adjustments $edition_tag

	local action=${2:-}
	if [ -z "$action" ]; then
		print_usage
		die "invalid arguments"
	fi

	# Perform distro-specific adjustments.
	do_distro_adjustments

	local crio_restart_pending=false

	case "$action" in
	install)
		mkdir -p ${host_var_lib_sysbox_deploy_k8s}
		install_precheck

		# Prevent new pods being scheduled till sysbox installation/update is completed.
		add_taint_to_node "${k8s_taints}"

		# Install CRI-O (if necessary)
		if [[ "$do_crio_install" == "true" ]]; then
			add_label_to_node "crio-runtime=installing"
			deploy_crio_installer_service
			remove_crio_installer_service
			config_crio
			# if running on GKE patch the CRI-O config
			if $(check_is_gke); then
				echo "Configuring CRI-O for GKE"
				config_crio_for_gke
			fi
			crio_restart_pending=true
			echo "yes" >${host_var_lib_sysbox_deploy_k8s}/crio_installed
		fi

		# Install or update Sysbox
		if [[ "$do_sysbox_install" == "true" ]] ||
			[[ "$do_sysbox_update" == "true" ]]; then
			add_label_to_node "sysbox-runtime=installing"
			install_sysbox_deps
			install_sysbox
			# Adjust cri-o's config to account for Sysbox presence and tag its restart flag
			# accordingly. Notice that this is only needed if cri-o is being installed, there's
			# no need to do anything in case of sysbox being updated.
			if [[ "$do_crio_install" == "true" ]]; then
				config_crio_for_sysbox
				crio_restart_pending=true
			fi
			# Configure containerd for sysbox-runc when using containerd 2.0 with userns support
			if is_containerd_with_userns; then
				local config_rc=0
				config_containerd_for_sysbox || config_rc=$?
				case "${config_rc}" in
				0)
					sysbox_containerd_runtime="true"
					;;
				1)
					echo "WARNING: failed to configure containerd for sysbox-runc" >&2
					;;
				4)
					# RKE2/k3s node: containerd is managed by the
					# k3s/rke2(-agent) service. The config is written but the
					# runtime is registered only after that service restarts;
					# don't restart it here (it would take down this
					# daemonset) and don't wait for a runtime handler that
					# can't show up yet. Proceed to untaint as usual.
					echo "WARNING: sysbox-runc runtime will be registered when the k3s/rke2 service is restarted" >&2
					echo "WARNING: restart the $(get_k8s_service_name) service (or the node) to register the sysbox-runc runtime" >&2
					;;
				*)
					# The config was updated but containerd could not be
					# restarted: don't wait for a runtime handler that can't
					# show up until containerd restarts; warn and proceed to
					# untaint as usual.
					echo "WARNING: sysbox-runc runtime will be registered when containerd restarts" >&2
					;;
				esac
			fi
			echo "yes" >${host_var_lib_sysbox_deploy_k8s}/sysbox_installed
			echo "$os_kernel_release" >${host_var_lib_sysbox_deploy_k8s}/os_kernel_release
		fi

		if [[ "$crio_restart_pending" == "true" ]]; then
			restart_crio
		fi

		# Switch the K8s runtime to CRI-O (if necessary)
		#
		# Note: this will configure the Kubelet to use CRI-O and restart it,
		# thereby killing all pods on the K8s node (including this daemonset).
		# The K8s control plane will then re-create the pods, but this time
		# with CRI-O. The operation can take up to 1 minute.
		if [[ "$do_kubelet_use_crio" == "true" ]]; then
			if [[ "$k8s_runtime" != "crio" ]]; then
				echo "yes" >${host_var_lib_sysbox_deploy_k8s}/kubelet_reconfigured
				deploy_kubelet_config_service
			fi

			# Kubelet config service cleanup
			if [ -f ${host_var_lib_sysbox_deploy_k8s}/kubelet_reconfigured ]; then
				remove_kubelet_config_service
				rm -f ${host_var_lib_sysbox_deploy_k8s}/kubelet_reconfigured
				echo "Kubelet reconfig completed."
			fi

			add_label_to_node "crio-runtime=running"
		fi

		# Remove all the sysbox pods in the node to ensure that the newly installed/updated
		# sysbox binaries are used. No action will be taken if this daemonset is being updated
		# with no changes to the sysbox runtime or any of its dependencies.
		if [[ "$do_sysbox_install" == "true" ]] ||
			[[ "$do_sysbox_update" == "true" ]] ||
			[[ "$sysbox_install_in_progress" == "true" ]]; then
			delete_sysbox_pods
		fi

		# Make sure the kubelet picked up the sysbox-runc runtime handler
		# before untainting the node, so that sysbox pods aren't scheduled
		# on a node where the runtime was never registered (issue #1068).
		if [[ "${sysbox_containerd_runtime}" == "true" ]] &&
			[[ "$do_sysbox_install" == "true" || "$do_sysbox_update" == "true" ]]; then
			wait_for_sysbox_runtime_handler || die "the kubelet did not report the sysbox-runc runtime handler in time"
		fi

		add_label_to_node "sysbox-runtime=running"
		rm_taint_from_node "${k8s_taints}"

		if [[ "$do_sysbox_install" == "true" ]] || [[ "$sysbox_install_in_progress" == "true" ]]; then
			if [[ "$do_kubelet_use_crio" == "true" ]]; then
				echo "The k8s runtime on this node is CRI-O + Sysbox."
			else
				echo "The k8s runtime on this node is containerd + Sysbox."
			fi
			echo "$sysbox_edition installation completed (version $sysbox_version)."

		elif [[ "$do_sysbox_update" == "true" ]]; then
			echo "$sysbox_edition update completed (version $sysbox_version)."
		fi
		;;

	cleanup)
		mkdir -p ${host_var_lib_sysbox_deploy_k8s}

		# Prevent new pods being scheduled during sysbox cleanup phase.
		add_taint_to_node "${k8s_taints}"

		# Switch the K8s runtime away from CRI-O (but only if this daemonset installed CRI-O previously)
		if [ -f ${host_var_lib_sysbox_deploy_k8s}/crio_installed ] && [[ "$k8s_runtime" == "crio" ]]; then
			add_label_to_node "crio-runtime=removing"

			# Note: this will restart kubelet with the prior runtime (not
			# CRI-O), thereby killing all pods (including this daemonset)
			echo "yes" >${host_var_lib_sysbox_deploy_k8s}/kubelet_reconfigured
			deploy_kubelet_unconfig_service
		fi

		if [ -f ${host_var_lib_sysbox_deploy_k8s}/kubelet_reconfigured ]; then
			remove_kubelet_unconfig_service
			rm -f ${host_var_lib_sysbox_deploy_k8s}/kubelet_reconfigured
			echo "Kubelet reconfig completed."
		fi

		# Uninstall Sysbox
		if [ -f ${host_var_lib_sysbox_deploy_k8s}/sysbox_installed ]; then
			add_label_to_node "sysbox-runtime=removing"
			if [ -f ${host_var_lib_sysbox_deploy_k8s}/crio_installed ]; then
				unconfig_crio_for_sysbox
				crio_restart_pending=true
			else
				unconfig_containerd_for_sysbox
			fi
			remove_sysbox
			remove_sysbox_deps
			rm -f ${host_var_lib_sysbox_deploy_k8s}/sysbox_installed
			rm -f ${host_var_lib_sysbox_deploy_k8s}/os_kernel_release
			rm_label_from_node "sysbox-runtime"
			echo "$sysbox_edition removal completed."
		fi

		# Uninstall CRI-O
		if [ -f ${host_var_lib_sysbox_deploy_k8s}/crio_installed ]; then
			deploy_crio_removal_service
			remove_crio_removal_service
			crio_restart_pending=false
			rm -f ${host_var_lib_sysbox_deploy_k8s}/crio_installed
			rm_label_from_node "crio-runtime"
			echo "CRI-O removal completed."
		fi

		rm -rf ${host_var_lib_sysbox_deploy_k8s}

		if [[ "$crio_restart_pending" == "true" ]]; then
			restart_crio
		fi

		# Remove all the sysbox pods in the node to ensure that no sysbox pods are
		# left behind in an inconsistent state.
		delete_sysbox_pods

		rm_taint_from_node "${k8s_taints}"
		;;

	*)
		echo invalid arguments
		print_usage
		;;
	esac

	# This script will be called as a daemonset. Do not return, otherwise the
	# daemonset will restart and rexecute the script
	echo "Done."

	sleep infinity
}

# Only run main when the script is executed directly, not when it is sourced
# (e.g., by the unit test harness, which sources it to exercise the functions
# above).
if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
	main "$@"
fi
