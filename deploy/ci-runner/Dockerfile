# One GitHub Actions runner with a Docker daemon of its own.
#
# Our jobs bind fixed ports and fixed container names, so two of them cannot
# share a Docker host. Each runner is a container with its own daemon and its
# own network, which lets the jobs run unchanged beside each other on one large
# machine. README.md says what is shared and who may run here.
FROM ubuntu:24.04@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09

ENV DEBIAN_FRONTEND=noninteractive LANG=C.UTF-8

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates curl gnupg git jq unzip zip xz-utils zstd rsync sudo \
      iproute2 iptables procps lsb-release build-essential pkg-config \
      python3 python3-venv python3-pip zsh libsecret-tools shellcheck openssl \
      file openssh-client docker.io docker-buildx docker-compose-v2 \
 && curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg \
      -o /usr/share/keyrings/githubcli.gpg \
 && echo "deb [arch=amd64 signed-by=/usr/share/keyrings/githubcli.gpg] https://cli.github.com/packages stable main" \
      > /etc/apt/sources.list.d/github-cli.list \
 && curl -fsSL https://dl.google.com/linux/linux_signing_key.pub \
      | gpg --dearmor -o /usr/share/keyrings/google.gpg \
 && echo "deb [arch=amd64 signed-by=/usr/share/keyrings/google.gpg] https://dl.google.com/linux/chrome/deb/ stable main" \
      > /etc/apt/sources.list.d/google-chrome.list \
 && apt-get update && apt-get install -y gh google-chrome-stable \
 && rm -rf /var/lib/apt/lists/*

RUN useradd -m -u 1001 -s /bin/bash -G docker,sudo runner \
 && echo 'runner ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/runner

# The distribution register.sh copies from. Its checksum is the one GitHub
# publishes with the release.
RUN curl -fsSL -o /tmp/runner.tgz https://github.com/actions/runner/releases/download/v2.339.1/actions-runner-linux-x64-2.339.1.tar.gz \
 && echo "54f810059f43463d2caf9d57fec2fc04fab8f57fd207c6d77be57ff7f07ba11f  /tmp/runner.tgz" | sha256sum -c - \
 && mkdir -p /opt/actions-runner-dist && tar xzf /tmp/runner.tgz -C /opt/actions-runner-dist \
 && rm /tmp/runner.tgz && apt-get update && /opt/actions-runner-dist/bin/installdependencies.sh \
 && rm -rf /var/lib/apt/lists/*

COPY entrypoint.sh /usr/local/bin/af-runner-entrypoint
COPY job-hook.sh /usr/local/bin/af-job-hook.sh
RUN chmod 755 /usr/local/bin/af-runner-entrypoint /usr/local/bin/af-job-hook.sh \
 && touch /etc/af-ci-runner-container

ENTRYPOINT ["/usr/local/bin/af-runner-entrypoint"]
