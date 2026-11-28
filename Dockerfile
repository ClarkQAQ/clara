ARG BASE_IMAGE
FROM ${BASE_IMAGE}

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl tzdata \
    && rm -rf /var/lib/apt/lists/*

COPY clara-cloud-linux-amd64 /usr/local/bin/clara-cloud

WORKDIR /data
ENV LISTEN=0.0.0.0:8080 DATA_ROOT=/data/data
EXPOSE 8080
ENTRYPOINT ["clara-cloud"]
CMD ["server"]
