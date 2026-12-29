FROM golang:1.26.12-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe
WORKDIR /app
COPY . /app
RUN go build
EXPOSE 8080
CMD ["/app/gleam"]
