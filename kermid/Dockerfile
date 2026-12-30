# syntax=docker/dockerfile:1
# Compile on the build machine and cross-compile for the target: no emulation.
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=docker
ARG TARGETOS TARGETARCH TARGETVARIANT
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/kermid ./cmd/kermid

FROM scratch
COPY --from=build /out/kermid /kermid
COPY configs /etc/kermid
COPY LICENSE THIRD_PARTY.md /licenses/
COPY LICENSES /licenses/LICENSES
ENV KERMID_CONFIGPATH=/etc/kermid
EXPOSE 8888
ENTRYPOINT ["/kermid"]
CMD ["run"]
