FROM --platform=$BUILDPLATFORM alpine:3.23 AS certificates
RUN apk add --no-cache ca-certificates

FROM scratch
ARG TARGETPLATFORM
COPY --from=certificates /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY ${TARGETPLATFORM}/arvancloud-account-exporter /
USER 65534:65534
EXPOSE 9817
ENTRYPOINT ["/arvancloud-account-exporter"]
