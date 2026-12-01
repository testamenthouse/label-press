# Label Press: one small program, built here and shipped with nothing else in the image.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod *.go index.html icon.png ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /label-press .

FROM scratch
# Needed to reach Shopify over HTTPS.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /label-press /label-press
ENV LABEL_PRESS_DATA=/data LABEL_PRESS_BIND=0.0.0.0
VOLUME /data
EXPOSE 8737
HEALTHCHECK --interval=30s --timeout=3s --start-period=2s CMD ["/label-press", "--health"]
ENTRYPOINT ["/label-press"]
