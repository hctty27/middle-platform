FROM python:3.12-alpine
WORKDIR /app
COPY feishu.py .
USER 65534:65534
CMD ["python", "-B", "-u", "feishu.py"]
