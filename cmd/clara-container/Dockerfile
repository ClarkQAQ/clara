ARG BASE_IMAGE=debian:bookworm-slim
FROM ${BASE_IMAGE}

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/*

COPY clara-container-linux-amd64 /usr/local/bin/clara-container

WORKDIR /data
ENTRYPOINT ["clara-container", "--data", "/data"]
