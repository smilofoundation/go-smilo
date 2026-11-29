# Build Geth in a stock Go builder container
FROM golang:1.25-alpine AS builder

RUN apk add --no-cache gcc musl-dev linux-headers git

# Extra Go build tags. "faulty" builds the byzantine node used by the regression
# tests, never use it for a real node.
ARG GO_TAGS=""

ADD . /go-smilo
WORKDIR /go-smilo
RUN CGO_ENABLED=1 go build -buildvcs=false -mod=vendor -tags "$GO_TAGS" -o /out/geth ./src/blockchain/smilobft/cmd/geth

# Pull Geth into a second stage deploy alpine container
FROM alpine:3.20

RUN apk add --no-cache ca-certificates
COPY --from=builder /out/geth /usr/local/bin/

EXPOSE 8545 8546 30303 30303/udp
ENTRYPOINT ["geth"]
