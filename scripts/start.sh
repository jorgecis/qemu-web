#!/bin/bash
set -e

echo "Starting Backend Server..."
cd /app/server
./server &

echo "Starting Nginx..."
nginx -g 'daemon off;'
