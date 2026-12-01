FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /ingest-api ./cmd/ingestor \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /worker ./cmd/worker

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /ingest-api /ingest-api
COPY --from=build /worker /worker
EXPOSE 8082
ENTRYPOINT ["/ingest-api"]
