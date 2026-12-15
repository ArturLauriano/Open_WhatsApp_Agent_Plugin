FROM golang:1.27.4-bookworm AS build
WORKDIR /src
COPY go.* ./
RUN go mod download
COPY *.go *.sql ./
RUN CGO_ENABLED=0 go build -trimpath -o /bridge .

FROM debian:bookworm-slim
ARG WDM_UID=1000
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/* && useradd --uid "$WDM_UID" monitor && mkdir /session /source && chown monitor /session /source
COPY --from=build /bridge /usr/local/bin/bridge
USER monitor
ENTRYPOINT ["bridge"]
