# SPDX-License-Identifier: Apache-2.0
# Build with the archive-only context prepared by the release command.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG VERSION
ARG REVISION
LABEL org.opencontainers.image.version=$VERSION \
      org.opencontainers.image.revision=$REVISION \
      org.opencontainers.image.licenses="Apache-2.0"
ADD delino-gateway.tar.gz /opt/delino-gateway/
USER 65532:65532
ENV DELINO_GATEWAY_ADDR=:8080
EXPOSE 8080
ENTRYPOINT ["/opt/delino-gateway/delino-gateway"]
CMD ["serve"]
