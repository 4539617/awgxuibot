# app_api.py — HTTP API для Android-приложения.
#
# Приложение входит по одноразовому коду из бота, получает токен и по нему
# забирает со всех Cascade-серверов из config.yaml по одному ключу (пир
# "<username>_app" в интерфейсе AWGXUIBOT). API-ключи Cascade в приложение
# не передаются — только готовые .conf пользователя.
#
#   POST /app/v1/activate   {"code": "ABCD2345"} -> {"token", "servers": [...]}
#   GET  /app/v1/servers    Authorization: Bearer <token> -> {"servers": [...]}
#
# server: {"id", "label", "config"} либо {"id", "label", "error"}.
import asyncio
import logging
import secrets
import sqlite3
import time
from typing import Callable, Dict, List, Optional

from aiohttp import web

from cascade_client import CascadeClient, CascadeAPIError, AWGXUIBOT_IFACE_NAME

logger = logging.getLogger(__name__)

CODE_ALPHABET = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"  # без похожих символов
CODE_LEN = 8
CODE_TTL_SEC = 15 * 60
SERVER_TIMEOUT_SEC = 25
MAX_FAILS = 10          # неверных кодов с одного IP ...
FAILS_WINDOW_SEC = 600  # ... за это окно


class AppApi:
    def __init__(self, config, db_path: str, is_allowed: Callable[[int], bool],
                 on_peer_created: Optional[Callable[[str, str], None]] = None):
        self._config = config
        self._db_path = db_path
        self._is_allowed = is_allowed
        self._on_peer_created = on_peer_created
        self._user_locks: Dict[int, asyncio.Lock] = {}
        self._fails: Dict[str, List[float]] = {}
        self._ensure_db()

    # ── БД ───────────────────────────────────────────────────────────────────

    def _ensure_db(self):
        with sqlite3.connect(self._db_path) as conn:
            conn.execute("""
                CREATE TABLE IF NOT EXISTS app_codes (
                    code       TEXT PRIMARY KEY,
                    user_id    INTEGER NOT NULL,
                    username   TEXT NOT NULL,
                    expires_at REAL NOT NULL
                )
            """)
            conn.execute("""
                CREATE TABLE IF NOT EXISTS app_tokens (
                    token      TEXT PRIMARY KEY,
                    user_id    INTEGER NOT NULL,
                    username   TEXT NOT NULL,
                    created_at REAL NOT NULL
                )
            """)

    def create_code(self, user_id: int, username: str) -> str:
        """Новый одноразовый код входа (предыдущие коды пользователя аннулируются)."""
        code = "".join(secrets.choice(CODE_ALPHABET) for _ in range(CODE_LEN))
        with sqlite3.connect(self._db_path) as conn:
            conn.execute("DELETE FROM app_codes WHERE user_id=? OR expires_at<?", (user_id, time.time()))
            conn.execute(
                "INSERT INTO app_codes (code, user_id, username, expires_at) VALUES (?,?,?,?)",
                (code, user_id, username, time.time() + CODE_TTL_SEC),
            )
        return code

    def _consume_code(self, code: str):
        with sqlite3.connect(self._db_path) as conn:
            row = conn.execute(
                "SELECT user_id, username, expires_at FROM app_codes WHERE code=?", (code,)
            ).fetchone()
            if not row:
                return None
            conn.execute("DELETE FROM app_codes WHERE code=?", (code,))
        if row[2] < time.time():
            return None
        return row[0], row[1]

    def _new_token(self, user_id: int, username: str) -> str:
        token = secrets.token_urlsafe(32)
        with sqlite3.connect(self._db_path) as conn:
            conn.execute(
                "INSERT INTO app_tokens (token, user_id, username, created_at) VALUES (?,?,?,?)",
                (token, user_id, username, time.time()),
            )
        return token

    def _user_by_token(self, token: str):
        with sqlite3.connect(self._db_path) as conn:
            return conn.execute(
                "SELECT user_id, username FROM app_tokens WHERE token=?", (token,)
            ).fetchone()

    # ── Выдача ключей со всех серверов ───────────────────────────────────────

    async def _server_entry(self, srv, peer_name: str) -> dict:
        entry = {"id": srv.cascade_id, "label": srv.label}
        try:
            async with CascadeClient(
                url=srv.url, api_key=srv.api_key, username=srv.username,
                password=srv.password, label=srv.label,
            ) as client:
                iface = await client.get_or_create_awgxuibot_interface()
                iface_id = iface.get("id")
                if not iface_id:
                    raise CascadeAPIError("нет ID интерфейса " + AWGXUIBOT_IFACE_NAME)
                peers = await client.list_peers(iface_id)
                peer = next((p for p in peers if p.get("name") == peer_name), None)
                if peer is None:
                    peer = await client.create_peer(iface_id, peer_name)
                    if self._on_peer_created and peer.get("id"):
                        self._on_peer_created(peer["id"], peer_name)
                entry["config"] = await client.get_peer_config(iface_id, peer["id"])
        except Exception as e:
            logger.warning(f"[app_api] {srv.cascade_id}: {e}")
            entry["error"] = str(e)[:200]
        return entry

    async def _provision(self, user_id: int, username: str) -> List[dict]:
        peer_name = f"{username}_app"
        lock = self._user_locks.setdefault(user_id, asyncio.Lock())
        async with lock:
            servers = self._config.get_cascade_servers()
            tasks = [
                asyncio.wait_for(self._server_entry(s, peer_name), SERVER_TIMEOUT_SEC)
                for s in servers
            ]
            results = await asyncio.gather(*tasks, return_exceptions=True)
        out = []
        for srv, res in zip(servers, results):
            if isinstance(res, Exception):
                res = {"id": srv.cascade_id, "label": srv.label,
                       "error": f"{type(res).__name__}: {res}"[:200]}
            out.append(res)
        return out

    # ── HTTP ─────────────────────────────────────────────────────────────────

    def _too_many_fails(self, ip: str) -> bool:
        now = time.time()
        fails = [t for t in self._fails.get(ip, []) if now - t < FAILS_WINDOW_SEC]
        self._fails[ip] = fails
        return len(fails) >= MAX_FAILS

    async def _activate(self, request: web.Request) -> web.Response:
        ip = request.remote or "?"
        if self._too_many_fails(ip):
            return web.json_response({"error": "too many attempts"}, status=429)
        try:
            body = await request.json()
            code = str(body.get("code", "")).strip().upper()
        except Exception:
            return web.json_response({"error": "bad request"}, status=400)
        user = self._consume_code(code) if code else None
        if not user:
            self._fails.setdefault(ip, []).append(time.time())
            return web.json_response({"error": "invalid or expired code"}, status=403)
        user_id, username = user
        if not self._is_allowed(user_id):
            return web.json_response({"error": "access denied"}, status=403)
        token = self._new_token(user_id, username)
        servers = await self._provision(user_id, username)
        logger.info(f"[app_api] активация приложения user_id={user_id}, серверов={len(servers)}")
        return web.json_response({"token": token, "servers": servers})

    async def _servers(self, request: web.Request) -> web.Response:
        auth = request.headers.get("Authorization", "")
        token = auth[7:].strip() if auth.startswith("Bearer ") else ""
        user = self._user_by_token(token) if token else None
        if not user:
            return web.json_response({"error": "unauthorized"}, status=401)
        user_id, username = user
        if not self._is_allowed(user_id):
            return web.json_response({"error": "access denied"}, status=403)
        return web.json_response({"servers": await self._provision(user_id, username)})

    async def start(self, port: int) -> web.AppRunner:
        app = web.Application()
        app.router.add_post("/app/v1/activate", self._activate)
        app.router.add_get("/app/v1/servers", self._servers)
        runner = web.AppRunner(app)
        await runner.setup()
        await web.TCPSite(runner, "0.0.0.0", port).start()
        logger.info(f"✅ API приложения запущен на порту {port}")
        return runner
