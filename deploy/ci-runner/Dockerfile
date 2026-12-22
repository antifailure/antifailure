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
 && curl -fsSL https://www.postgresql.org/media/keys/ACCC4CF8.asc \
      | gpg --dearmor -o /usr/share/keyrings/pgdg.gpg \
 && echo "deb [arch=amd64 signed-by=/usr/share/keyrings/pgdg.gpg] https://apt.postgresql.org/pub/repos/apt noble-pgdg main" \
      > /etc/apt/sources.list.d/pgdg.list \
 && apt-get update && apt-get install -y gh google-chrome-stable postgresql-client-17 postgresql-client-18 \
 && rm -rf /var/lib/apt/lists/*

RUN curl -fsSL -o /tmp/helm.tgz https://get.helm.sh/helm-v3.22.1-linux-amd64.tar.gz \
 && echo "896cf63684a42a723d61c980369d6e588330927deb13676ca0d85006dd6da0ea  /tmp/helm.tgz" | sha256sum -c - \
 && tar xzf /tmp/helm.tgz -C /usr/local/bin --strip-components=1 linux-amd64/helm && rm /tmp/helm.tgz

RUN useradd -m -u 1001 -s /bin/bash -G docker,sudo runner \
 && echo 'runner ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/runner

# The distribution register.sh copies from. Its checksum is the one GitHub
# publishes with the release.
RUN curl -fsSL -o /tmp/runner.tgz https://github.com/actions/runner/releases/download/v2.339.1/actions-runner-linux-x64-2.339.1.tar.gz \
 && echo "54f810059f43463d2caf9d57fec2fc04fab8f57fd207c6d77be57ff7f07ba11f  /tmp/runner.tgz" | sha256sum -c - \
 && mkdir -p /opt/actions-runner-dist && tar xzf /tmp/runner.tgz -C /opt/actions-runner-dist \
 && rm /tmp/runner.tgz && apt-get update && /opt/actions-runner-dist/bin/installdependencies.sh \
 && rm -rf /var/lib/apt/lists/*

# Go and Node where the setup actions look before they download. When a workflow
# asks for a version that is not here, the action fetches it as it always did.
ENV RUNNER_TOOL_CACHE=/opt/hostedtoolcache AGENT_TOOLSDIRECTORY=/opt/hostedtoolcache
RUN set -e; put() { dir="$RUNNER_TOOL_CACHE/$1/$2/x64"; mkdir -p "$dir"; curl -fsSL -o /tmp/tool "$3"; \
      echo "$4  /tmp/tool" | sha256sum -c -; tar xf /tmp/tool -C "$dir" --strip-components=1; touch "$dir.complete"; rm /tmp/tool; }; \
    put go 1.26.12 https://dl.google.com/go/go1.26.12.linux-amd64.tar.gz 625e6b3f7170876645a980a9c5813c1bba8b3182ba2d06f002b8dcbb599b9f1f; \
    put node 22.24.0 https://nodejs.org/dist/v22.24.0/node-v22.24.0-linux-x64.tar.xz d97f6cf3dcda8aac8401ffc168b0e6b6debb387a10816752e40e4bc88de33fa2; \
    put node 24.24.0 https://nodejs.org/dist/v24.24.0/node-v24.24.0-linux-x64.tar.xz e18f625c59096773a08eabc889e41a9b44a265478ca3ad36441b66f8216dde17; \
    put node 26.15.1 https://nodejs.org/dist/v26.15.1/node-v26.15.1-linux-x64.tar.xz 382e7f8a496c242fcfa2063d23d7904cb5b0629a6cb059e26548f047511e41ae
RUN apt-get update && PATH="$RUNNER_TOOL_CACHE/node/24.24.0/x64/bin:$PATH" npx --yes playwright@1.64.1 install-deps chromium \
 && rm -rf /var/lib/apt/lists/* /root/.npm && chown -R runner:runner "$RUNNER_TOOL_CACHE"

COPY entrypoint.sh /usr/local/bin/af-runner-entrypoint
COPY buildkitd.toml /home/runner/.docker/buildx/buildkitd.default.toml
COPY job-hook.sh /usr/local/bin/af-job-hook.sh
RUN chmod 755 /usr/local/bin/af-runner-entrypoint /usr/local/bin/af-job-hook.sh \
 && chown -R runner:runner /home/runner/.docker && touch /etc/af-ci-runner-container

ENTRYPOINT ["/usr/local/bin/af-runner-entrypoint"]
