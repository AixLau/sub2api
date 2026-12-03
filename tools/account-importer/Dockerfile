FROM node:22-bookworm-slim AS node
FROM python:3.12-slim-bookworm AS source
ARG AUTH_SOURCE_COMMIT=44c27a8a2ae5e08d37bb68ab007a335782b43467
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates
RUN git init /opt/any-auto-register \
    && git -C /opt/any-auto-register remote add origin https://github.com/zc-zhangchen/any-auto-register.git \
    && git -C /opt/any-auto-register fetch --depth=1 origin "${AUTH_SOURCE_COMMIT}" \
    && git -C /opt/any-auto-register archive FETCH_HEAD | tar -x -C /opt/any-auto-register
COPY upstream-performance.patch /tmp/upstream-performance.patch
RUN git -C /opt/any-auto-register apply /tmp/upstream-performance.patch

FROM python:3.12-slim-bookworm
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 \
    ACCOUNT_IMPORT_AUTH_SOURCE=/opt/any-auto-register
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=source /opt/any-auto-register/platforms /opt/any-auto-register/platforms
COPY --from=source /opt/any-auto-register/core /opt/any-auto-register/core
COPY --from=source /opt/any-auto-register/services /opt/any-auto-register/services
COPY --from=source /opt/any-auto-register/scripts /opt/any-auto-register/scripts
WORKDIR /app
COPY requirements.txt ./
RUN pip install --no-cache-dir -r requirements.txt
COPY *.py ./
COPY static ./static
RUN python -c 'from local_relogin import _load_upstream, DEFAULT_SOURCE_DIR; _load_upstream(DEFAULT_SOURCE_DIR)' \
    && node --version
RUN python - <<'PYTHON'
from pathlib import Path
from shutil import copyfile

from curl_cffi.requests import Session

from local_relogin import DEFAULT_SOURCE_DIR, _load_upstream

_load_upstream(DEFAULT_SOURCE_DIR)
from platforms.chatgpt.protocol.sentinel_quickjs import SENTINEL_VERSION, _ensure_sdk_file

destination = Path("/opt/account-importer-sentinel") / SENTINEL_VERSION / "sdk.js"
destination.parent.mkdir(parents=True)
with Session() as session:
    download = _ensure_sdk_file(session, 10000)
    copyfile(download, destination)
    download.unlink()
PYTHON
RUN node --check /opt/account-importer-sentinel/*/sdk.js
ENV ACCOUNT_IMPORT_SENTINEL_SDK_DIR=/opt/account-importer-sentinel
USER 10001:10001
CMD ["python", "web_service.py"]
