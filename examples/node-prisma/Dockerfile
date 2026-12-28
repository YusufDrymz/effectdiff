FROM node:24.24.0-alpine3.25
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --omit=dev
COPY schema.prisma ./
RUN npx prisma generate --schema schema.prisma
COPY server.js ./
CMD ["node", "server.js"]
