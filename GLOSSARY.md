# Skipli

Skipli is a real-time board management tool. This glossary covers how its running copies are named and measured.

## Language

**Serverless Deployment**:
The running copy of Skipli that people use, hosted on compute that AWS manages.
_Avoid_: The app, the Lambda version

**Server Deployment**:
A temporary copy of Skipli's API on one or more servers we manage, which exists only for a Benchmark.
_Avoid_: Non-serverless platform, the EC2 version

**Benchmark**:
One repeatable workload run against a Server Deployment to find its Capacity. The Serverless Deployment is never benchmarked.
_Avoid_: Load test, stress test

**Capacity**:
The highest load a Server Deployment sustains while at most 1% of requests fail, p95 response time is under 500 ms and p99 is under 1 second. It is stated in requests per second and in Concurrent Users.
_Avoid_: Limit, maximum throughput

**Concurrent User**:
A simulated person who opens the app and then sends one request every 10 seconds on average, 80% opening boards and 20% editing tasks.
_Avoid_: Virtual user, connection
