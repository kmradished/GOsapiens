FROM golang:1.24.0-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/server ./cmd/server \
    && CGO_ENABLED=0 go build -trimpath -o /out/ranking ./cmd/ranking \
    && CGO_ENABLED=0 go build -trimpath -o /out/profile-api ./cmd/profile-api

FROM alpine:3.21.3 AS runtime
WORKDIR /app
USER 10001:10001

FROM runtime AS backend
COPY --from=build /out/server /app/server
EXPOSE 8080
ENTRYPOINT ["/app/server"]

FROM runtime AS ranking
COPY --from=build /out/ranking /app/ranking
EXPOSE 9091
ENTRYPOINT ["/app/ranking", "-addr", "0.0.0.0:9091"]

FROM runtime AS profile-api
COPY --from=build /out/profile-api /app/profile-api
EXPOSE 8081
ENTRYPOINT ["/app/profile-api", "-addr", "0.0.0.0:8081"]
