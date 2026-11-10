"""Playwright headless browser tools: navigate, scrape, screenshot.

A single lazily-started Chromium instance is shared; each call uses a fresh
isolated context so sessions never leak between tasks. Only http(s) URLs are
allowed and private/loopback targets are refused (SSRF guard).
"""
from __future__ import annotations

import asyncio
import base64
import ipaddress
import socket
from typing import Any, Dict
from urllib.parse import urlparse

from . import ToolError, register

NAV_TIMEOUT_MS = 30_000
MAX_TEXT = 50_000
MAX_CONCURRENT = 3

_lock = asyncio.Lock()
_sem = asyncio.Semaphore(MAX_CONCURRENT)
_pw: Any = None
_browser: Any = None


async def _get_browser() -> Any:
    global _pw, _browser
    async with _lock:
        if _browser is None or not _browser.is_connected():
            try:
                from playwright.async_api import async_playwright
            except ImportError as e:
                raise ToolError(
                    "playwright is not installed (pip install playwright && playwright install chromium)"
                ) from e
            if _pw is None:
                _pw = await async_playwright().start()
            _browser = await _pw.chromium.launch(
                headless=True, args=["--no-sandbox", "--disable-dev-shm-usage", "--disable-gpu"]
            )
        return _browser


async def close_browser() -> None:
    global _pw, _browser
    async with _lock:
        if _browser is not None:
            await _browser.close()
            _browser = None
        if _pw is not None:
            await _pw.stop()
            _pw = None


async def _check_url(url: Any) -> str:
    if not isinstance(url, str):
        raise ToolError("'url' is required")
    p = urlparse(url)
    if p.scheme not in ("http", "https") or not p.hostname:
        raise ToolError("only absolute http(s) URLs are allowed")
    loop = asyncio.get_running_loop()
    try:
        infos = await loop.getaddrinfo(p.hostname, None, type=socket.SOCK_STREAM)
    except socket.gaierror as e:
        raise ToolError(f"cannot resolve host: {p.hostname}") from e
    for info in infos:
        ip = ipaddress.ip_address(info[4][0].split("%")[0])
        if ip.is_private or ip.is_loopback or ip.is_link_local or ip.is_reserved or ip.is_multicast:
            raise ToolError("refusing to access private or loopback address")
    return url


class _Page:
    """Async context manager yielding a page in an isolated context."""

    def __init__(self, url: str, wait_until: str = "load", viewport: Dict[str, int] | None = None):
        self.url, self.wait_until, self.viewport = url, wait_until, viewport
        self.ctx: Any = None

    async def __aenter__(self) -> "_Page":
        await _sem.acquire()
        try:
            browser = await _get_browser()
            self.ctx = await browser.new_context(
                viewport=self.viewport or {"width": 1280, "height": 800}
            )
            self.page = await self.ctx.new_page()
            self.page.set_default_timeout(NAV_TIMEOUT_MS)

            async def guard(route: Any) -> None:  # re-check redirects of top-level navigations
                req = route.request
                if req.is_navigation_request():
                    try:
                        await _check_url(req.url)
                    except ToolError:
                        await route.abort()
                        return
                await route.continue_()

            await self.page.route("**/*", guard)
            self.resp = await self.page.goto(self.url, wait_until=self.wait_until)
            return self
        except BaseException:
            await self._cleanup()
            raise

    async def _cleanup(self) -> None:
        try:
            if self.ctx is not None:
                await self.ctx.close()
        finally:
            _sem.release()

    async def __aexit__(self, *exc: Any) -> None:
        await self._cleanup()


_WAIT = {"type": "string", "enum": ["load", "domcontentloaded", "networkidle"]}


def _wait(args: Dict[str, Any]) -> str:
    w = args.get("wait_until", "load")
    if w not in ("load", "domcontentloaded", "networkidle"):
        raise ToolError("invalid wait_until")
    return w


@register(
    "browser_navigate",
    "Open a URL in a headless browser and return title, final URL, status and visible text.",
    {"type": "object", "properties": {"url": {"type": "string"}, "wait_until": _WAIT},
     "required": ["url"]},
)
async def browser_navigate(args: Dict[str, Any]) -> Dict[str, Any]:
    url = await _check_url(args.get("url"))
    async with _Page(url, _wait(args)) as p:
        text = await p.page.inner_text("body")
        return {
            "url": p.page.url,
            "status": p.resp.status if p.resp else None,
            "title": await p.page.title(),
            "text": text[:MAX_TEXT],
            "truncated": len(text) > MAX_TEXT,
        }


@register(
    "browser_scrape",
    "Extract data from a page: text/html/attribute of elements matching a CSS selector, or all links.",
    {"type": "object", "properties": {
        "url": {"type": "string"},
        "selector": {"type": "string", "description": "CSS selector; omit for whole body."},
        "extract": {"type": "string", "enum": ["text", "html", "links"], "description": "Default text."},
        "attribute": {"type": "string", "description": "Return this attribute instead of text."},
        "limit": {"type": "integer", "description": "Max elements (default 50)."},
        "wait_until": _WAIT},
     "required": ["url"]},
)
async def browser_scrape(args: Dict[str, Any]) -> Dict[str, Any]:
    url = await _check_url(args.get("url"))
    selector = args.get("selector") or "body"
    mode = args.get("extract", "text")
    attr = args.get("attribute")
    limit = max(1, min(int(args.get("limit", 50)), 500))
    if mode not in ("text", "html", "links"):
        raise ToolError("invalid extract mode")
    async with _Page(url, _wait(args)) as p:
        if mode == "links":
            sel = selector if selector != "body" else "a[href]"
            items = await p.page.eval_on_selector_all(
                sel,
                "els => els.map(e => ({text: (e.innerText||'').trim(), href: e.href}))"
                ".filter(x => x.href)",
            )
            total = len(items)
            items = items[:limit]
        else:
            loc = p.page.locator(selector)
            total = await loc.count()
            items = []
            for i in range(min(total, limit)):
                el = loc.nth(i)
                if attr:
                    items.append(await el.get_attribute(attr))
                elif mode == "html":
                    items.append(await el.inner_html())
                else:
                    items.append((await el.inner_text()).strip())
        out, size = [], 0
        for it in items:  # cap total payload
            size += len(str(it))
            if size > MAX_TEXT:
                break
            out.append(it)
        return {"url": p.page.url, "title": await p.page.title(), "count": total,
                "items": out, "truncated": len(out) < total}


@register(
    "browser_screenshot",
    "Take a PNG screenshot of a URL; returns base64 image data.",
    {"type": "object", "properties": {
        "url": {"type": "string"},
        "full_page": {"type": "boolean"},
        "selector": {"type": "string", "description": "Screenshot only this element."},
        "width": {"type": "integer"}, "height": {"type": "integer"},
        "wait_until": _WAIT},
     "required": ["url"]},
)
async def browser_screenshot(args: Dict[str, Any]) -> Dict[str, Any]:
    url = await _check_url(args.get("url"))
    vp = {"width": max(200, min(int(args.get("width", 1280)), 3840)),
          "height": max(200, min(int(args.get("height", 800)), 2160))}
    async with _Page(url, _wait(args), vp) as p:
        if args.get("selector"):
            png = await p.page.locator(args["selector"]).first.screenshot()
        else:
            png = await p.page.screenshot(full_page=bool(args.get("full_page", False)))
        return {"url": p.page.url, "mime": "image/png", "bytes": len(png),
                "data_base64": base64.b64encode(png).decode("ascii")}
