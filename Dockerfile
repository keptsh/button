# syntax=docker/dockerfile:1
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/button . && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/button /button
COPY --from=build --chown=65532:65532 /out/data /data
ENV PORT=8085 KEPT_DATA=/data
EXPOSE 8085
VOLUME ["/data"]
USER nonroot:nonroot
ENTRYPOINT ["/button"]
