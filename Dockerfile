FROM alpine:3.23 AS certificates
RUN apk add --no-cache ca-certificates

FROM scratch
COPY --from=certificates /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY arvancloud-account-exporter /
USER 65534:65534
EXPOSE 9817
ENTRYPOINT ["/arvancloud-account-exporter"]
