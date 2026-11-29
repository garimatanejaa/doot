FROM golang:1.26 AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -o /doot ./cmd/doot

FROM gcr.io/distroless/static
COPY --from=build /doot /doot
ENTRYPOINT ["/doot"]
