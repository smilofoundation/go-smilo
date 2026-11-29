# Image of the private transaction manager (Smilo-blackbox) used by the regression
# tests, wrapping the binary which the blackbox unit tests run.
#
#   docker build -f build/docker/blackbox.Dockerfile -t quay.io/smilo/smilo-blackbox:latest build/third-party
FROM debian:bookworm-slim

COPY blackbox-v2-0 /usr/local/bin/blackbox

EXPOSE 9000
ENTRYPOINT ["blackbox"]
