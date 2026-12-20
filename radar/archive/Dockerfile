FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl hdf5-tools openssh-client rsync zstd && rm -rf /var/lib/apt/lists/*
RUN groupadd -g 950 archiv && useradd -u 950 -g 950 -M -d /nonexistent -s /usr/sbin/nologin archiv
COPY archive.sh /archive.sh
USER 950:950
CMD ["/bin/sh", "/archive.sh"]
