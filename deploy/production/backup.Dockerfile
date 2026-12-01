FROM postgres:18.7-trixie@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328 AS runtime
RUN apt-get -o APT::Update::Error-Mode=any update \
    && apt-get -o Acquire::Retries=0 install -y --no-install-recommends --only-upgrade apt libapt-pkg7.0 \
    && dpkg --compare-versions "$(dpkg-query -W -f='${Version}' apt)" ge 3.0.4 \
    && apt-get install -y --no-install-recommends --only-upgrade libssl3t64 openssl libpcre2-8-0 \
        libperl5.40 perl perl-base perl-modules-5.40 libsasl2-2 libsasl2-modules-db \
        zlib1g libpam-modules libpam-modules-bin libpam-runtime libpam0g \
    && rm -rf /var/lib/apt/lists/*
COPY --chmod=0755 scripts/postgres-backup.sh /usr/local/bin/ocservia-postgres-backup
COPY --chmod=0755 deploy/production/backup-entrypoint.sh /usr/local/bin/ocservia-backup-entrypoint
USER postgres:postgres
ENTRYPOINT ["/usr/local/bin/ocservia-backup-entrypoint"]
