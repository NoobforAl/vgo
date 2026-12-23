#!/bin/sh
# Runs the real tests of the NFS and SMB synced folders in a privileged
# container, see "make test-netfolders-docker". /tmp must be a tmpfs: NFS cannot
# export the file system of a container.
set -eu
[ -f /.dockerenv ] || { echo "run this in a container only" >&2; exit 1; }

# The machine is a network namespace with one cable to this computer.
ip netns add machine
ip link add cable0 type veth peer name cable1 netns machine
ip addr add 10.77.0.1/24 dev cable0
ip link set cable0 up
ip -n machine addr add 10.77.0.2/24 dev cable1
ip -n machine link set cable1 up
ip -n machine link set lo up

cd /src
go test -c -o /tmp/folders.test ./internal/syncedfolder
go test -c -o /tmp/ui.test ./internal/ui
/tmp/ui.test -test.v -test.timeout 3m -test.run OnATerminal

mount -t nfsd nfsd /proc/fs/nfsd 2>/dev/null || true
rpcbind 2>/dev/null || true
echo '# a line of the user' > /etc/exports
echo '/tmp/other 192.0.2.1(ro,no_subtree_check,fsid=9)' >> /etc/exports
chmod 644 /etc/exports
mkdir -p /tmp/other

# Samba stands for the computer with the shares.
mkdir -p /tmp/share && chmod 777 /tmp/share
useradd -M tester
password="p'w,\$(x) \"q\""
printf '%s\n%s\n' "$password" "$password" | smbpasswd -s -a tester >/dev/null
printf '[global]\nserver min protocol = SMB3_00\nmap to guest = never\n[one]\npath = /tmp/share\nread only = no\n' > /etc/samba/smb.conf
smbd -D
# Records the mode and owner of the file with the credentials, then mounts.
cat > /usr/local/sbin/mount.cifs <<'WRAPPER'
#!/bin/sh
for a; do case $a in credentials=*) f=${a#credentials=}; stat -c '%a %u' "${f%%,*}" > /tmp/credentials.seen ;; esac; done
exec /usr/sbin/mount.cifs "$@"
WRAPPER
chmod 755 /usr/local/sbin/mount.cifs

# As a user who needs sudo, with a server that does not run yet.
cd /tmp
sudo -u me VGO_TEST_NFS=1 /tmp/folders.test -test.v -test.timeout 3m -test.run 'TestRealNFS'
sudo -u me VGO_TEST_SMB=one /tmp/folders.test -test.v -test.timeout 3m -test.run 'TestRealSMB'
