# Alpine 3.23 supplies the vips7 compatibility headers required by bimg.
FROM golang:1.26.8-alpine3.23 AS prebuild

ENV GO111MODULE="auto"

WORKDIR /data/

RUN cat /etc/resolv.conf

RUN apk update && \
    apk add -U tzdata && \
    apk add upx && \
    cp /usr/share/zoneinfo/Asia/Shanghai /etc/localtime && \
    echo "Asia/Shanghai" > /etc/timezone

RUN apk add vips-dev g++

FROM prebuild AS builder

WORKDIR /app

COPY go.mod go.sum ./

RUN go mod download

RUN go install github.com/BetaGoRobot/go_utils/cmd/tools/warmup@master

COPY . .

RUN warmup .

RUN cd cmd/larkrobot && \
    go build -o /app/larkrobot

FROM kevinmatt/deps AS runner

COPY --from=builder /go/pkg/mod/github.com/yanyiwu/gojieba@v1.4.7/deps/cppjieba/dict /go/pkg/mod/github.com/yanyiwu/gojieba@v1.4.7/deps/cppjieba/dict
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /usr/share/zoneinfo/ /usr/share/zoneinfo
COPY --from=builder /app/larkrobot /larkrobot
# COPY --from=builder /app/fonts /data/fonts
# COPY --from=builder /app/assets/images /data/images

WORKDIR /

CMD ["./larkrobot"]