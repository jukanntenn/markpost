# syntax=docker/dockerfile:1
# postgres:17-alpine plus the pgBackRest client and the scheduled jobs that
# drive it, so archive_command and the backup schedule both run inside the DB
# container itself (MRFC 2026-07-09-wal-archival-disaster-recovery). Compose
# builds this image locally from the app dir (the playbook copies backup.py
# there) and it is never pushed or registry-pulled. A derived image is required
# because the official pgbackrest/pgbackrest image is glibc/Ubuntu and cannot
# run inside musl-based postgres:17-alpine; Alpine's community repo ships the
# same tool.
FROM postgres:17-alpine
RUN apk add --no-cache pgbackrest python3
COPY backup.py /usr/local/bin/backup.py
# busybox crond loads only root-owned crontab files and runs each as the user
# it is named after. MAILTO= keeps job output on the container's stdout and
# stderr instead of handing it to a sendmail the image does not have.
COPY <<'EOF' /etc/markpost/crontabs/postgres
MAILTO=
45 4 * * * /usr/local/bin/backup.py backup
30 5 * * * /usr/local/bin/backup.py check
EOF
COPY <<'EOF' /usr/local/bin/markpost-entrypoint.sh
#!/bin/sh
# postgres must stay PID 1: it answers the SIGTERM of a stop with a fast
# shutdown, and crond does not forward signals. crond therefore runs beside it,
# in the foreground of this shell, so its jobs inherit the container's stdio.
crond -f -d 8 -c /etc/markpost/crontabs &
exec docker-entrypoint.sh "$@"
EOF
RUN chmod 755 /usr/local/bin/markpost-entrypoint.sh /usr/local/bin/backup.py \
    && python3 -m py_compile /usr/local/bin/backup.py \
    && rm -rf /usr/local/bin/__pycache__
# Setting ENTRYPOINT clears a CMD inherited from the base image.
CMD ["postgres"]
ENTRYPOINT ["markpost-entrypoint.sh"]
