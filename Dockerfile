# The once binary, built beforehand (CI builds once-amd64 and once-arm64;
# `make image` builds the local one), alone on a minimal image. `once serve`
# runs from it, and a pod's init container copies the binary out of it:
#
#   command: ["/once", "copy", "/once-bin/once"]
FROM gcr.io/distroless/static-debian12:nonroot

ARG TARGETARCH
COPY once-${TARGETARCH} /once

USER 65532:65532
ENTRYPOINT ["/once"]
CMD ["serve"]
