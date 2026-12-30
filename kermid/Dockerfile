# syntax=docker/dockerfile:1
FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=docker
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/kermid ./cmd/kermid

FROM scratch
COPY --from=build /out/kermid /kermid
COPY configs /etc/kermid
COPY LICENSE THIRD_PARTY.md /licenses/
COPY LICENSES /licenses/LICENSES
ENV KERMID_CONFIGPATH=/etc/kermid
EXPOSE 8888
ENTRYPOINT ["/kermid"]
CMD ["run"]
