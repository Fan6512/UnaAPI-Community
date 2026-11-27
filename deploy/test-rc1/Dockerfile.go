ARG GO_IMAGE
FROM ${GO_IMAGE}
RUN apt-get update && apt-get install -y --no-install-recommends socat && rm -rf /var/lib/apt/lists/*
COPY services/business-api/go.mod services/business-api/go.sum /deps/current/
COPY --from=olddeps services/business-api/go.mod services/business-api/go.sum /deps/old/
RUN cd /deps/current && go mod download all && cd /deps/old && go mod download all
COPY services/business-api /build/business-api
COPY deploy/test-rc1/channel-fixture.go /build/business-api/.rc1-fixture/main.go
RUN cd /build/business-api && CGO_ENABLED=0 go build -trimpath -o /usr/local/bin/rc1-channel-fixture ./.rc1-fixture
WORKDIR /work/current/services/business-api
