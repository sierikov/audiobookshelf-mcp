FROM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /audiobookshelf-mcp ./cmd/audiobookshelf-mcp

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /audiobookshelf-mcp /usr/local/bin/
ENTRYPOINT ["audiobookshelf-mcp"]
