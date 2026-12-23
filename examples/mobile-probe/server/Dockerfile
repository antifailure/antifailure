# The probe environment, as the manifest builds it. Runs as the node user the
# image already carries rather than as root, so the container has nothing more
# to give away than the one file it serves.
FROM node:24-alpine

WORKDIR /app
COPY server.mjs /app/server.mjs

# The image's own non root user. No shell, no package install, no writable
# directory beyond this one.
USER node

EXPOSE 3000
CMD ["node", "/app/server.mjs"]
