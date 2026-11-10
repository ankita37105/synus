FROM python:3.11-slim

ENV PYTHONUNBUFFERED=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    PIP_NO_CACHE_DIR=1 \
    PLAYWRIGHT_BROWSERS_PATH=/ms-playwright

WORKDIR /app
COPY requirements.txt .
RUN pip install -r requirements.txt \
    && playwright install --with-deps chromium \
    && rm -rf /var/lib/apt/lists/*

COPY nx_worker ./nx_worker

RUN useradd --create-home --uid 10001 nx \
    && mkdir -p /data && chown nx:nx /data
USER nx
ENV NX_CRON_DB=/data/nx_cron.db
VOLUME ["/data"]

CMD ["python", "-m", "nx_worker"]
