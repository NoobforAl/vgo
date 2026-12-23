# A Linux host with libvirt and QEMU for the libvirt integration test:
# make integration-libvirt. The test needs no KVM; QEMU emulates the machine.
FROM golang:1.27

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      libvirt-daemon-system libvirt-clients libvirt-daemon-driver-qemu \
      qemu-system-x86 qemu-utils dnsmasq-base iptables nftables iproute2 \
      openssh-client rsync ansible-core \
 && rm -rf /var/lib/apt/lists/*

COPY start.sh /usr/local/bin/start-libvirt
RUN chmod +x /usr/local/bin/start-libvirt

ENTRYPOINT ["start-libvirt"]
