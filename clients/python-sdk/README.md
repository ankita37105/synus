# nexus-client

Small typed sync + async Python client (httpx) for the Nexus hub. Anchored to `docs/API.md` and `engine-go/internal/contracts/contracts.go`.

```python
from nexus_client import NexusClient

with NexusClient("https://hub.example.com") as c:
    c.login("ada@example.com", "correct horse battery staple")   # or c.register(...)
    print(c.balance().balance_usd)
    print([t.title for t in c.threads()])
    page = c.events(since=0); print(page.head)
    c.save_key("openrouter", "byok", "sk-or-v1-...")
    print(c.chat("openai/gpt-4o-mini", [{"role": "user", "content": "hi"}]).text)
    for chunk in c.chat_stream("openai/gpt-4o-mini", [{"role": "user", "content": "hi"}]):
        print(chunk.delta, end="")
```

Async: `AsyncNexusClient` has identical methods (`await`, `async for chunk in c.chat_stream(...)`, `await c.aclose()`).

Errors raise `NexusAPIError(status_code, message)` from the `{"error":{"message"}}` envelope (402 = zero balance, 502 = upstream failure).

Not covered: the `/ws` WebSocket (use `events(since)` for pull sync).
