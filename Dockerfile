FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN mkdir /data && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/alert-engine .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/alert-engine /alert-engine
# The runtime user (65532) must own the journal directory.
COPY --from=build --chown=65532:65532 /data /data
ENV PORT=8080 DATA_DIR=/data
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/alert-engine"]
CMD ["serve"]
