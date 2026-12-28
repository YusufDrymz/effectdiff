FROM php:8.4.29-cli-alpine3.25
RUN apk add --no-cache $PHPIZE_DEPS \
    && pecl install redis-6.4.0 \
    && docker-php-ext-enable redis \
    && docker-php-ext-install pdo_mysql \
    && apk del $PHPIZE_DEPS
WORKDIR /app
COPY index.php ./
CMD ["sh", "-c", "exec php -S 0.0.0.0:$PORT index.php"]
