# The image of the server. Build it with .github/scripts/image.sh, which compiles the server and
# gives this file a context that holds linux/amd64/permit-mcp and linux/arm64/permit-mcp alone:
# nothing of the checkout reaches the image.
#
# distroless static holds CA certificates and time zone data, and no shell or package manager.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG TARGETARCH
COPY --chmod=0555 linux/${TARGETARCH}/permit-mcp /usr/local/bin/permit-mcp
LABEL org.opencontainers.image.source="https://github.com/permitio/permit-mcp" \
  org.opencontainers.image.licenses="MIT"
# A number, so that Kubernetes can check that the user is not root.
USER 65532:65532
# The server listens on loopback by default, which nothing outside the container reaches.
ENV PERMIT_MCP_LISTEN=:8080
EXPOSE 8080
# When Valkey sends a reply that nobody asked for, its client closes the connection with this set,
# and ends the whole process without. It reads this before the server can set it.
ENV VALKEY_NO_PROTOCOL_BUG_PANIC=true
ENTRYPOINT ["/usr/local/bin/permit-mcp"]
CMD ["http"]
