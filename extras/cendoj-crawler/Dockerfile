FROM mcr.microsoft.com/playwright/python:v1.45.0-jammy

WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY crawler.py .

ENV CENDOJ_HEADLESS=1
ENV CENDOJ_ONE_SHOT=0
CMD ["python3", "/app/crawler.py"]
