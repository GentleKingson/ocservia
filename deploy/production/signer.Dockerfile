FROM golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34 AS build
WORKDIR /src/signer
COPY signer/go.mod signer/go.sum ./
RUN go mod download
COPY signer/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ocserv-signer .

FROM scratch
COPY --from=build /out/ocserv-signer /ocserv-signer
USER 65532:65532
ENTRYPOINT ["/ocserv-signer"]
CMD ["serve"]
EXPOSE 9443
