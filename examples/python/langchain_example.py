#!/usr/bin/env python3
"""
Cobweb LangChain Integration Example

To run:
    pip install langchain-openai
    python langchain_example.py
"""

import os
from langchain_openai import ChatOpenAI

def main():
    # Initialize LangChain ChatOpenAI pointing to Cobweb Gateway
    llm = ChatOpenAI(
        openai_api_base=os.getenv("BG_GATEWAY_URL", "http://localhost:8080/v1"),
        openai_api_key=os.getenv("BG_API_KEY", "bg-sk-your-app-api-key"),
        model_name="deepseek-chat",
        temperature=0.2,
    )

    print("=== Invoking LangChain via Cobweb Gateway ===")
    response = llm.invoke("What are 3 key features of an enterprise AI gateway?")
    print(response.content)

if __name__ == "__main__":
    main()
