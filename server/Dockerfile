FROM node:24-alpine AS frontend
WORKDIR /src
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
ARG VITE_REVERB_PUBLIC_KEY
ARG VITE_REVERB_HOST
ARG VITE_REVERB_PORT
ARG VITE_REVERB_SCHEME
RUN VITE_REVERB_APP_KEY="$VITE_REVERB_PUBLIC_KEY" npm run build

FROM golang:1.27-alpine AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /app-bin .

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=backend /app-bin ./app
COPY --from=backend /src/resources ./resources
COPY --from=frontend /src/public ./public
RUN mkdir -p storage
EXPOSE 10000
CMD ["sh", "-c", "APP_URL=https://${RENDER_EXTERNAL_HOSTNAME} ./app migrate --force && exec env APP_URL=https://${RENDER_EXTERNAL_HOSTNAME} ./app"]
