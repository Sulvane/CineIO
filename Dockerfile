# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build

ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /src

COPY go.mod *.go ./

RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/cineio .

# distroless/static includes CA roots and runs as a non-root user.
FROM gcr.io/distroless/static-debian12:nonroot

ENV PORT=5069

EXPOSE 5069

COPY --from=build /out/cineio /usr/local/bin/cineio

ENTRYPOINT ["/usr/local/bin/cineio"]
