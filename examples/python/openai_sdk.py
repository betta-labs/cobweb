#!/usr/bin/env python3
"""
Cobweb Python OpenAI SDK Quickstart Example

To run:
    pip install openai
    python openai_sdk.py
"""

import os
from openai import OpenAI

# Connect to Cobweb Gateway endpoint
client = OpenAI(
    base_url=os.getenv("BG_GATEWAY_URL", "http://localhost:8080/v1"),
    api_key=os.getenv("BG_API_KEY", "bg-sk-your-app-api-key"),
)

def main():
    print("=== Cobweb Non-Streaming Chat Completion ===")
    response = client.chat.completions.create(
        model="gpt-4o",  # Cobweb routes this to target provider based on configured rules
        messages=[
            {"role": "system", "content": "You are a helpful enterprise AI assistant."},
            {"role": "user", "content": "Hello! Explain what Cobweb AI Gateway does in 2 sentences."}
        ],
        temperature=0.7,
    )
    print("Response:", response.choices[0].message.content)
    print("Usage:", response.usage)

    print("\n=== Cobweb Streaming SSE Chat Completion ===")
    stream = client.chat.completions.create(
        model="claude-3-5-sonnet-20241022",
        messages=[{"role": "user", "content": "Write a 3-line haiku about cloud reliability."}],
        stream=True,
    )
    for chunk in stream:
        if chunk.choices and chunk.choices[0].delta.content:
            print(chunk.choices[0].delta.content, end="", flush=True)
    print("\n")

if __name__ == "__main__":
    main()
