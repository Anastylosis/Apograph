# A NAS stand-in: OpenSSH with SFTP and rsync, one user owning the library.
FROM alpine:3.22
ARG UID=1000
ARG GID=1000
RUN apk add --no-cache openssh-server openssh-sftp-server openssh-client rsync \
	&& addgroup -g "$GID" nas && adduser -D -u "$UID" -G nas -s /bin/sh nas \
	&& passwd -u nas \
	&& mkdir -p /etc/ssh/keys \
	&& printf '%s\n' 'HostKey /etc/ssh/keys/ssh_host_ed25519_key' 'PasswordAuthentication no' \
		'KbdInteractiveAuthentication no' 'AuthorizedKeysFile /etc/ssh/authorized_keys/%u' \
		'Subsystem sftp internal-sftp' >/etc/ssh/sshd_config
COPY entrypoint.sh /entrypoint.sh
EXPOSE 22
ENTRYPOINT ["/entrypoint.sh"]
