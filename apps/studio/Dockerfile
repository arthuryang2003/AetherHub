FROM node:22-alpine
WORKDIR /app
COPY --chown=node:node server.mjs package.json ./
COPY --chown=node:node public ./public
RUN mkdir -p /app/data && chown node:node /app/data
USER node
ENV HOST=0.0.0.0 PORT=3001 STUDIO_ACCESS=public NODE_ENV=production
EXPOSE 3001
CMD ["node", "server.mjs"]
