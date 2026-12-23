#!/bin/sh
# Starts libvirt in a container without systemd, then runs the command.
set -eu

# A container has no cgroup tree of its own that libvirt could use, and no
# security module.
cat >>/etc/libvirt/qemu.conf <<'CONF'
security_driver = "none"
cgroup_controllers = []
CONF

mkdir -p /run/dbus /run/libvirt
virtlogd --daemon
libvirtd --daemon

tries=0
until virsh -c qemu:///system uri >/dev/null 2>&1; do
  tries=$((tries + 1))
  if [ "$tries" -ge 60 ]; then
    echo "libvirtd did not start" >&2
    exit 1
  fi
  sleep 1
done

# The storage pool that an ordinary installation has.
if ! virsh -c qemu:///system pool-info default >/dev/null 2>&1; then
  virsh -c qemu:///system pool-define-as default dir --target /var/lib/libvirt/images >/dev/null
  virsh -c qemu:///system pool-build default >/dev/null
  virsh -c qemu:///system pool-autostart default >/dev/null
fi
virsh -c qemu:///system pool-start default >/dev/null 2>&1 || true

exec "$@"
