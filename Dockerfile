FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/qamem ./cmd/qamem

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build /out/qamem /usr/local/bin/qamem
ENV QAMEM_DATA_DIR=/data
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["qamem"]
