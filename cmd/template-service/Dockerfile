FROM golang:1.25-alpine AS build
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/template-service ./cmd/template-service

FROM alpine:3.20
RUN apk add --no-cache ca-certificates && adduser -D -H -u 10001 app
COPY --from=build /out/template-service /template-service
COPY templates/*.yaml /templates/
ENV TEMPLATES_DIR=/templates
USER app
CMD ["/template-service"]
