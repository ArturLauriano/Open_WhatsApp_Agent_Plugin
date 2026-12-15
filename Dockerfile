FROM python:3.11-slim AS base
ARG WDM_UID=1000
RUN useradd --uid "$WDM_UID" --create-home monitor && mkdir -p /index /cache && chown monitor /index /cache
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 HF_HOME=/cache
WORKDIR /app
COPY monitor monitor
USER monitor
CMD ["python","-m","monitor.api"]

FROM base AS worker
COPY requirements-audio.txt .
RUN pip install --no-cache-dir --user -r requirements-audio.txt
CMD ["python","-m","monitor.worker"]

FROM base AS mcp
COPY requirements-mcp.txt .
RUN pip install --no-cache-dir --user -r requirements-mcp.txt
CMD ["python","-m","monitor.remote"]
