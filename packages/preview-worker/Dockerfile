FROM mcr.microsoft.com/playwright:v1.63.0-noble
WORKDIR /opt/preview-worker
COPY worker.mjs origins.mjs NOTICE LICENSE ./
COPY node_modules/playwright-core ./node_modules/playwright-core
USER pwuser
ENTRYPOINT ["node", "/opt/preview-worker/worker.mjs"]
