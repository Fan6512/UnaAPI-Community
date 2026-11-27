FROM docker.io/library/golang@sha256:ec3aee34931da53a73bcbfcd7a60a510a65efb101821b1a589ccc489d0b3dbe8 AS build
WORKDIR /src
COPY services/business-api/go.mod services/business-api/go.sum ./
RUN go version | grep -F 'go1.25.1' && GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org go mod download
COPY services/business-api/ ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -mod=readonly -trimpath -buildvcs=false -ldflags='-buildid=' -o /out/payment-reconcile-worker ./cmd/payment-reconcile-worker

FROM docker.io/library/debian@sha256:7b140f374b289a7c2befc338f42ebe6441b7ea838a042bbd5acbfca6ec875818
ARG SOURCE_COMMIT
LABEL org.opencontainers.image.revision="${SOURCE_COMMIT}"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/payment-reconcile-worker /usr/local/bin/payment-reconcile-worker
ENTRYPOINT ["/usr/local/bin/payment-reconcile-worker"]
