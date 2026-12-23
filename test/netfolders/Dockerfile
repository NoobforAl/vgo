# The computer for the real tests of the NFS and SMB synced folders.
FROM golang:1.27
RUN apt-get -qq update && DEBIAN_FRONTEND=noninteractive apt-get -yqq install --no-install-recommends \
      nfs-kernel-server samba cifs-utils sudo iproute2 iputils-ping kmod procps \
 && useradd -m -u 1000 me && echo 'me ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/me
