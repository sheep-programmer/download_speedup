# syntax=docker/dockerfile:1.6
FROM nginx:1.27-alpine

# Remove the default site; our configuration is mounted from /etc/nginx/conf.d/.
RUN rm -f /etc/nginx/conf.d/default.conf

# Tighten worker config: prefer epoll, raise file limit knob via cmdline ulimits.
RUN sed -i 's/worker_connections  1024;/worker_connections 4096;/' /etc/nginx/nginx.conf

HEALTHCHECK --interval=30s --timeout=5s --retries=3 \
    CMD wget -q --spider http://127.0.0.1/healthz || exit 1
