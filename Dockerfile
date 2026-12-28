# Built by goreleaser, which puts the binary of each platform next to this file.
# effectdiff starts everything through the docker command.
FROM docker:29-cli
ARG TARGETPLATFORM
RUN apk add --no-cache git \
	# The mounted repository belongs to the user of the host.
	&& git config --system --add safe.directory '*'
COPY $TARGETPLATFORM/effectdiff /usr/local/bin/effectdiff
ENTRYPOINT ["effectdiff"]
