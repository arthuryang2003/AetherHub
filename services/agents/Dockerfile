FROM python:3.12-slim
ENV PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
WORKDIR /service
COPY requirements.txt ./
RUN python -m pip install --no-cache-dir -r requirements.txt
COPY --chown=65532:65532 app.py logic.py upstream.py workflows.py k1kn.py ./
USER 65532:65532
RUN python -B -c "import app"
EXPOSE 8100
# Attach to a private service network only; do not publish this port to clients.
CMD ["uvicorn", "app:app", "--host", "0.0.0.0", "--port", "8100", "--no-access-log"]
