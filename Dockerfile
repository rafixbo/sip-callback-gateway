FROM python:3.12-slim
RUN apt-get update && apt-get install -y curl && rm -rf /var/lib/apt/lists/*
RUN pip install --no-cache-dir flask gtts
WORKDIR /app
COPY . /app
EXPOSE 5000 5060/udp 10000-20000/udp
CMD ["python3", "server.py"]
