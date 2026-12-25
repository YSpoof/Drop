FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG BUILD_SHA=dev
ENV CGO_ENABLED=0 BUILD_SHA=$BUILD_SHA
# The server embeds the client programs, so they are built first.
RUN scripts/build-clients.sh internal/downloads/files
RUN go build -trimpath -ldflags "-s -w -X drop/internal/build.Version=$BUILD_SHA" -o /server ./cmd/server

FROM scratch
COPY --from=build /server /server
# Production stands behind a Cloudflare Tunnel, which names the client's address
# in this header. Set it to an empty value to use the socket address.
ENV PORT=4321 DROP_CLIENT_IP_HEADER=CF-Connecting-IP
EXPOSE 4321
CMD ["/server"]
