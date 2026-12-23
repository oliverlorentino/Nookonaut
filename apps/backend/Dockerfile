FROM golang:1.26-alpine AS build
RUN --mount=type=bind,target=/src --mount=type=secret,id=build_ca,target=/etc/ssl/certs/ca-certificates.crt \
    cd /src && go mod download && go mod verify && \
    CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags="-s -w" -o /nookd . && mkdir /data

FROM scratch
LABEL org.opencontainers.image.source="https://github.com/oliverlorentino/Nookonaut"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build --chown=10001:10001 /data /data
COPY --from=build /nookd /nookd
USER 10001:10001
ENV NOOK_ADDR=:8080 NOOK_DATA_DIR=/data
EXPOSE 8080
HEALTHCHECK --interval=10s --start-period=3s --timeout=3s --retries=3 CMD ["/nookd","health"]
ENTRYPOINT ["/nookd"]
