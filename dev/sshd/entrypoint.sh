#!/bin/sh
set -eu
[ -f /etc/ssh/keys/ssh_host_ed25519_key ] || ssh-keygen -q -t ed25519 -N '' -f /etc/ssh/keys/ssh_host_ed25519_key
# sshd refuses keys readable by others; the mounted copy is fixed up here.
mkdir -p /etc/ssh/authorized_keys
cp /run/keys/authorized_keys /etc/ssh/authorized_keys/nas
chown root:root /etc/ssh/authorized_keys/nas && chmod 644 /etc/ssh/authorized_keys/nas
if [ -f /run/keys/copy_key ]; then
	install -d -o nas -g nas -m 700 /home/nas/.ssh
	install -o nas -g nas -m 600 /run/keys/copy_key /home/nas/.ssh/id_ed25519
fi
exec /usr/sbin/sshd -D -e
