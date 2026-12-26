# config.py - Multi-Server Configuration Manager
import os
import sys
import shutil
from datetime import datetime
from dataclasses import dataclass, field
from typing import Optional, List, Dict, Any
import sqlite3
import yaml
import aiohttp
import asyncio
from pathlib import Path
import logging

logger = logging.getLogger(__name__)


@dataclass
class CommonConfig:
    """Общие параметры для всех панелей"""
    xui_bot_token: str
    awg_bot_token: str = ""
    admin_ids: List[int] = field(default_factory=list)
    server_port: int = 443
    server_label: str = ""  # Метка сервера (сохраняется при обновлениях)
    api_timeout: int = 30
    xhttp_mode: str = "auto"
    tls_fingerprint: str = "edge"
    tls_alpn: str = "http/1.1"
    max_traffic_gb: int = 1000
    max_days: int = 3650
    min_days: int = 1
    default_traffic_gb: int = 100
    default_days: int = 30
    db_path: str = "/app/data/awgxuibot.db"
    db_backup_enabled: bool = True
    db_backup_interval: int = 24
    log_level: str = "INFO"
    log_file_enabled: bool = True
    log_file_path: str = "/app/logs/bot.log"
    log_max_size_mb: int = 10
    log_backup_count: int = 5
    allow_user_dns_queries: bool = False
    panel_monitoring_enabled: bool = True
    panel_check_interval: int = 30
    panel_failure_threshold: int = 3
    panel_check_timeout: int = 5


@dataclass
class PanelConfig:
    """Конфигурация конкретной панели"""
    panel_id: str
    alias: str
    enabled: bool
    location_label: str = ""
    xui_version: str = "latest"
    xui_url: str = ""
    xui_username: str = ""
    xui_password: str = ""
    xui_api_token: str = ""
    inbound_id: int = 1
    xui_db_path: str = "/etc/x-ui/x-ui.db"
    server_address: str = ""
    server_ip: str = ""
    transport: str = "tcp"
    security: str = "tls"
    tls_sni: str = ""
    tls_fingerprint: str = "chrome"
    reality_sni: str = ""
    reality_fingerprint: str = "chrome"
    reality_public_key: str = ""
    reality_private_key: str = ""
    reality_short_id: str = ""
    
    def is_v2(self) -> bool:
        """Проверка является ли версия 2.x"""
        return self.xui_version.startswith("2.")
    
    def is_v3(self) -> bool:
        """Проверка является ли версия 3.x или latest"""
        return self.xui_version.startswith("3.") or self.xui_version == "latest"
    
    def is_v3_new_api(self) -> bool:
        """Проверка использует ли версия новый API v3"""
        return self.xui_version == "latest" or self.xui_version.startswith("3.")
    
    def get_sni(self) -> str:
        """Получить SNI в зависимости от типа безопасности"""
        return self.tls_sni if self.security == "tls" else self.reality_sni
    
    def get_fingerprint(self) -> str:
        """Получить fingerprint в зависимости от типа безопасности"""
        return self.tls_fingerprint if self.security == "tls" else self.reality_fingerprint


@dataclass
class CascadeServerConfig:
    """Конфигурация одного Cascade-сервера"""
    cascade_id: str
    label: str
    url: str
    api_key: str = ""
    username: str = "admin"
    password: str = ""
    enabled: bool = True
    version: str = ""

    @property
    def auth_method(self) -> str:
        if self.api_key:
            return "token"
        if self.password:
            return "password"
        return "none"


class ConfigManager:
    """Менеджер конфигурации из config.yaml"""
    
    def __init__(self, config_path: str = "config.yaml"):
        self.config_path = Path(config_path)
        self.common: Optional[CommonConfig] = None
        self.panels: Dict[str, PanelConfig] = {}
        self.default_panel_id: Optional[str] = None
        self.cascade_servers: List[CascadeServerConfig] = []
        self.cascade_stubs: List[str] = []
        self._load_config()
    
    def _load_config(self):
        """Загрузить конфигурацию из YAML файла с автоматической миграцией"""
        logger.info(f"🔍 Загрузка конфигурации из: {self.config_path.absolute()}")
        
        # Проверяем наличие config.yaml
        if not self.config_path.exists():
            logger.warning(f"⚠️ Файл {self.config_path} не найден")
            
            # Проверяем наличие .env для автоматической миграции
            env_path = Path('.env')
            if env_path.exists():
                logger.info("🔄 Обнаружен .env файл, запуск автоматической миграции...")
                
                # Выполняем миграцию
                if self._migrate_env_to_yaml():
                    logger.info("✅ Миграция завершена успешно!")
                    logger.info(f"📄 Создан файл: {self.config_path}")
                    # Загружаем созданный config.yaml
                    return self._load_config()
                else:
                    logger.error("❌ Ошибка миграции")
                    raise FileNotFoundError(
                        "❌ Не удалось выполнить миграцию .env → config.yaml\n"
                        "💡 Проверьте .env файл или создайте config.yaml вручную из config.yaml.example"
                    )
            else:
                # Нет ни config.yaml, ни .env
                raise FileNotFoundError(
                    "❌ Не найден config.yaml\n"
                    "💡 Создайте config.yaml из config.yaml.example\n"
                    "💡 Или поместите .env файл для автоматической миграции"
                )
        
        try:
            with open(self.config_path, 'r', encoding='utf-8') as f:
                data = yaml.safe_load(f)
            
            if not data:
                logger.error("❌ config.yaml пустой")
                raise ValueError("config.yaml пустой или содержит некорректные данные")

            # ── Self-healing: добавляем секцию cascades: если её нет ────────────
            if 'cascades' not in data:
                logger.info("ℹ️  Секция cascades: не найдена в config.yaml — добавляем заглушку")
                stub = (
                    "\n# ── Cascade Web UI ──────────────────────────────────────────────────────────\n"
                    "# Заполните url и api_key чтобы включить создание AWG 3.0 ключей.\n"
                    "# api_key: Cascade UI → Settings → Tokens → Create token (ws_...)\n"
                    "cascades:\n"
                    "  cascade0:\n"
                    "    label: Master\n"
                    "    url: \"\"\n"
                    "    api_key: \"\"\n"
                    "    enabled: false\n"
                )
                with open(self.config_path, 'a', encoding='utf-8') as f:
                    f.write(stub)
                logger.info("✅ Заглушка cascades: добавлена в конец config.yaml")
                data['cascades'] = {
                    'cascade0': {'label': 'Master', 'url': '', 'api_key': '', 'enabled': False}
                }
            
            # Вспомогательная функция для безопасного преобразования в int
            def safe_int(value, default):
                """Безопасное преобразование значения в int"""
                if isinstance(value, int):
                    return value
                if isinstance(value, str):
                    # Удаляем возможные префиксы типа "int = "
                    value = value.replace('int =', '').replace('int=', '').strip()
                try:
                    return int(value)
                except (ValueError, TypeError):
                    return default
            
            # Вспомогательная функция для безопасного преобразования в bool
            def safe_bool(value, default):
                """Безопасное преобразование значения в bool"""
                if isinstance(value, bool):
                    return value
                if isinstance(value, str):
                    value = value.lower().strip()
                    if value in ('true', '1', 'yes', 'on'):
                        return True
                    if value in ('false', '0', 'no', 'off'):
                        return False
                return default
            
            # Загружаем общие параметры
            common_data = data.get('common', {})
            self.common = CommonConfig(
                xui_bot_token=common_data.get('xui_bot_token', ''),
                awg_bot_token=common_data.get('awg_bot_token', ''),
                admin_ids=common_data.get('admin_ids', []),
                server_port=safe_int(common_data.get('server_port', 443), 443),
                server_label=common_data.get('server_label', ''),  # Метка сервера
                api_timeout=safe_int(common_data.get('api_timeout', 30), 30),
                xhttp_mode=common_data.get('xhttp_mode', 'auto'),
                tls_fingerprint=common_data.get('tls_fingerprint', 'edge'),
                tls_alpn=common_data.get('tls_alpn', 'http/1.1'),
                max_traffic_gb=safe_int(common_data.get('max_traffic_gb', 1000), 1000),
                max_days=safe_int(common_data.get('max_days', 3650), 3650),
                min_days=safe_int(common_data.get('min_days', 1), 1),
                default_traffic_gb=safe_int(common_data.get('default_traffic_gb', 100), 100),
                default_days=safe_int(common_data.get('default_days', 30), 30),
                db_path=common_data.get('db_path', '/app/data/awgxuibot.db'),
                db_backup_enabled=safe_bool(common_data.get('db_backup_enabled', True), True),
                db_backup_interval=safe_int(common_data.get('db_backup_interval', 24), 24),
                log_level=common_data.get('log_level', 'INFO'),
                log_file_enabled=safe_bool(common_data.get('log_file_enabled', True), True),
                log_file_path=common_data.get('log_file_path', '/app/logs/bot.log'),
                log_max_size_mb=safe_int(common_data.get('log_max_size_mb', 10), 10),
                log_backup_count=safe_int(common_data.get('log_backup_count', 5), 5),
                allow_user_dns_queries=safe_bool(common_data.get('allow_user_dns_queries', False), False),
                # Panel Monitoring
                panel_monitoring_enabled=safe_bool(common_data.get('panel_monitoring_enabled', True), True),
                panel_check_interval=safe_int(common_data.get('panel_check_interval', 30), 30),
                panel_failure_threshold=safe_int(common_data.get('panel_failure_threshold', 3), 3),
                panel_check_timeout=safe_int(common_data.get('panel_check_timeout', 5), 5)
            )
            
            # Загружаем панели
            from urllib.parse import urlparse as _urlparse
            panels_data = data.get('panels', {})
            for panel_id, panel_data in panels_data.items():
                xui_url = panel_data.get('xui_url', '')
                # Если server_address не задан вручную — берём hostname из xui_url.
                # Это универсально работает и для IP, и для доменов.
                server_address = panel_data.get('server_address', '') or ''
                server_ip      = panel_data.get('server_ip', '') or ''
                if (not server_address or not server_ip) and xui_url:
                    host = _urlparse(xui_url).hostname or ''
                    if host:
                        if not server_address:
                            server_address = host
                        if not server_ip:
                            server_ip = host

                self.panels[panel_id] = PanelConfig(
                    panel_id=panel_id,
                    alias=panel_data.get('alias', panel_id),
                    enabled=panel_data.get('enabled', True),
                    location_label=panel_data.get('location_label', ''),
                    xui_version=panel_data.get('xui_version', '3.3.1'),
                    xui_url=xui_url,
                    xui_username=panel_data.get('xui_username', ''),
                    xui_password=panel_data.get('xui_password', ''),
                    xui_api_token=panel_data.get('xui_api_token', ''),
                    inbound_id=panel_data.get('inbound_id', 1),
                    xui_db_path=panel_data.get('xui_db_path', '/etc/x-ui/x-ui.db'),
                    server_address=server_address,
                    server_ip=server_ip,
                    transport=panel_data.get('transport', 'xhttp'),
                    security=panel_data.get('security', 'reality'),
                    tls_sni=panel_data.get('tls_sni', ''),
                    tls_fingerprint=panel_data.get('tls_fingerprint', 'chrome'),
                    reality_sni=panel_data.get('reality_sni', ''),
                    reality_fingerprint=panel_data.get('reality_fingerprint', 'chrome'),
                    reality_public_key=panel_data.get('reality_public_key') or '',
                    reality_private_key=panel_data.get('reality_private_key') or '',
                    reality_short_id=panel_data.get('reality_short_id') or ''
                )
            
            # Загружаем панель по умолчанию
            self.default_panel_id = data.get('default_panel')

            # Загружаем Cascade-серверы
            self.cascade_servers = []
            # Незаполненные записи — чтобы бот мог предупредить администратора
            self.cascade_stubs: List[str] = []
            cascades_data = data.get('cascades', {}) or {}
            for cid, srv in cascades_data.items():
                if not srv or not isinstance(srv, dict):
                    continue
                url = (srv.get('url') or '').strip()
                api_key = (srv.get('api_key') or srv.get('token') or '').strip()
                password = (srv.get('password') or '').strip()
                enabled = srv.get('enabled', True)

                # Запись-заглушка: url пустой ИЛИ явно enabled: false
                if not url or enabled is False:
                    label = (srv.get('label') or cid).strip()
                    self.cascade_stubs.append(label or cid)
                    logger.info(
                        f"ℹ️  Cascade {cid!r} ({label!r}): не настроен "
                        f"(url={'пустой' if not url else url!r}, enabled={enabled})"
                    )
                    continue

                self.cascade_servers.append(CascadeServerConfig(
                    cascade_id=cid,
                    label=(srv.get('label') or cid).strip(),
                    url=url,
                    api_key=api_key,
                    username=(srv.get('username') or 'admin').strip(),
                    password=password,
                    enabled=enabled,
                    version=srv.get('version') or '',
                ))
            
            logger.info(f"✅ Загружено панелей: {len(self.panels)}")
            logger.info(f"✅ Панель по умолчанию: {self.default_panel_id}")
            logger.info(f"✅ Загружено Cascade-серверов: {len(self.cascade_servers)}")
            
        except yaml.YAMLError as e:
            logger.error(f"❌ Ошибка парсинга YAML: {e}")
            raise ValueError(f"Ошибка парсинга config.yaml: {e}")
        except Exception as e:
            logger.error(f"❌ Ошибка загрузки config.yaml: {e}", exc_info=True)
            raise
    def reload_config(self):
        """Перезагрузить конфигурацию из YAML файла"""
        logger.info("🔄 Перезагрузка конфигурации из config.yaml...")
        self._load_config()
        logger.info("✅ Конфигурация успешно перезагружена")
    
    
    def _load_from_env(self):
        """Загрузить конфигурацию из .env (НЕ ИСПОЛЬЗУЕТСЯ - только для миграции)"""
        logger.error("❌ Прямая загрузка из .env больше не поддерживается")
        logger.error("💡 Используйте config.yaml или запустите автоматическую миграцию")
        raise RuntimeError("Загрузка из .env не поддерживается. Используйте config.yaml")
    
    def _migrate_env_to_yaml(self) -> bool:
        """
        Автоматическая миграция .env → config.yaml
        Использует функцию из migrate_env_to_yaml.py
        """
        try:
            # Импортируем функцию миграции
            sys.path.insert(0, str(Path(__file__).parent))
            from migrate_env_to_yaml import migrate_env_to_yaml
            
            env_path = Path('.env')
            
            # Выполняем миграцию
            success = migrate_env_to_yaml(env_path, self.config_path)
            
            return success
            
        except ImportError as e:
            logger.error(f"❌ Не удалось импортировать модуль миграции: {e}")
            return False
        except Exception as e:
            logger.error(f"❌ Ошибка миграции: {e}")
            return False
    
    def get_panel(self, panel_id: str) -> Optional[PanelConfig]:
        """Получить конфигурацию панели по ID"""
        return self.panels.get(panel_id)
    
    def get_default_panel(self) -> Optional[PanelConfig]:
        """Получить панель по умолчанию"""
        if self.default_panel_id:
            return self.panels.get(self.default_panel_id)
        return None
    
    def get_all_panels(self) -> Dict[str, PanelConfig]:
        """Получить все панели"""
        return self.panels

    def get_cascade_servers(self) -> List[CascadeServerConfig]:
        """Получить список настроенных (заполненных) Cascade-серверов"""
        return self.cascade_servers

    def get_cascade_stubs(self) -> List[str]:
        """Получить метки незаполненных Cascade-записей (url пустой или enabled: false)"""
        return self.cascade_stubs

    def get_current_panel_id(self) -> Optional[str]:
        """Получить ID текущей активной панели"""
        return self.default_panel_id
    
    def switch_default_panel(self, panel_id: str) -> bool:
        """Переключить панель по умолчанию"""
        if panel_id not in self.panels:
            return False
        
        self.default_panel_id = panel_id
        
        # Сохраняем в config.yaml
        try:
            if self.config_path.exists():
                with open(self.config_path, 'r', encoding='utf-8') as f:
                    data = yaml.safe_load(f) or {}
                
                data['default_panel'] = panel_id
                
                with open(self.config_path, 'w', encoding='utf-8') as f:
                    yaml.dump(data, f, default_flow_style=False, allow_unicode=True)
                
                logger.info(f"✅ Панель по умолчанию изменена на: {panel_id}")
                return True
        except Exception as e:
            logger.error(f"❌ Ошибка сохранения: {e}")
            return False
        
        return True
    
    def switch_panel(self, panel_id: str) -> bool:
        """Алиас для switch_default_panel (обратная совместимость)"""
        return self.switch_default_panel(panel_id)
    
    def create_xui_config_from_panel(self, panel_id: str):
        """Создает XUICompat объект из конфигурации панели"""
        from dataclasses import dataclass
        
        panel = self.get_panel(panel_id)
        if not panel:
            return None
        
        @dataclass
        class XUICompat:
            url: str
            username: str
            password: str
            inbound_id: int
            db_path: str
            api_timeout: int
            version: str
            api_token: str = ""
            
            def is_v2(self) -> bool:
                """Проверка является ли версия 2.x"""
                return self.version.startswith("2.")
            
            def is_v3(self) -> bool:
                """Проверка является ли версия 3.x или latest"""
                return self.version.startswith("3.") or self.version == "latest"
            
            def is_v3_new_api(self) -> bool:
                """Проверка использует ли версия новый API v3"""
                return self.version == "latest" or self.version.startswith("3.")
        
        return XUICompat(
            url=panel.xui_url,
            username=panel.xui_username,
            password=panel.xui_password,
            inbound_id=panel.inbound_id,
            db_path=panel.xui_db_path,
            api_timeout=self.common.api_timeout,
            version=panel.xui_version,
            api_token=panel.xui_api_token
        )
    
    async def fetch_and_update_panel_settings(self, panel_id: str, xui_client) -> bool:
        """Извлекает параметры из панели (transport, security, Reality) и обновляет конфигурацию"""
        try:
            import json
            import logging
            from urllib.parse import urlparse
            logger = logging.getLogger(__name__)
            
            panel = self.get_panel(panel_id)
            if not panel:
                logger.error(f"❌ Панель {panel_id} не найдена")
                return False

            # Автоматически определяем server_address из xui_url если он не задан вручную.
            # xui_url всегда содержит хост/IP (например https://185.218.19.28:57833/secret),
            # поэтому это самый надёжный источник — не зависит от настроек панели.
            if not panel.server_address and not panel.server_ip and panel.xui_url:
                parsed = urlparse(panel.xui_url)
                host = parsed.hostname or ''
                if host:
                    panel.server_address = host
                    panel.server_ip = host
                    logger.info(f"🌐 server_address определён из xui_url: {host}")

            logger.info(f"🔍 Извлечение параметров из панели {panel_id} через API")
            logger.info(f"   Inbound ID: {panel.inbound_id}")
            
            # Получаем данные inbound через API панели
            try:
                # xui_url содержит секретный путь, например: https://domain.com/secret_path
                # API находится по адресу: {xui_url}/panel/api/inbounds/get/{id}
                base_url = panel.xui_url.rstrip('/')
                api_url = f"{base_url}/panel/api/inbounds/get/{panel.inbound_id}"
                logger.info(f"   API URL: {api_url}")
                
                # Формируем заголовки с Bearer token
                headers = {
                    "Accept": "application/json",
                    "Authorization": f"Bearer {panel.xui_api_token}"
                }
                
                # Используем метод API для получения inbound
                response = await xui_client.session.get(
                    api_url,
                    headers=headers
                )
                
                if response.status != 200:
                    logger.warning(f"⚠️ API вернул статус {response.status}")
                    return False
                
                data = await response.json()
                
                if not data.get('success'):
                    logger.warning(f"⚠️ API вернул success=false")
                    return False
                
                inbound_data = data.get('obj')
                if not inbound_data:
                    logger.warning(f"⚠️ Нет данных inbound в ответе API")
                    return False
                
                # Извлекаем streamSettings
                stream_settings_str = inbound_data.get('streamSettings', '{}')
                stream_settings = json.loads(stream_settings_str) if isinstance(stream_settings_str, str) else stream_settings_str
                
                logger.info(f"✅ Stream settings получены через API")
                
            except Exception as e:
                logger.error(f"❌ Ошибка при получении данных через API: {e}")
                import traceback
                logger.error(traceback.format_exc())
                return False
            
            # Извлекаем transport (network)
            transport = stream_settings.get('network', 'tcp')
            logger.info(f"📡 Transport из API: {transport}")
            if transport:
                panel.transport = transport
            
            # Извлекаем security
            security = stream_settings.get('security', 'none')
            logger.info(f"🔒 Security из API: {security}")
            if security:
                panel.security = security
            
            # Если security == reality, извлекаем параметры Reality
            if security == 'reality':
                reality_config = stream_settings.get('realitySettings', {})
                logger.info(f"🎭 Reality config найден: {bool(reality_config)}")
                
                # SNI из serverNames
                sni = reality_config.get('serverNames', [''])[0] if reality_config.get('serverNames') else ''
                if sni:
                    panel.reality_sni = sni
                    logger.info(f"   SNI: {sni}")
                
                # Fingerprint и Public Key
                settings_obj = reality_config.get('settings', {})
                if isinstance(settings_obj, dict):
                    fingerprint = settings_obj.get('fingerprint', reality_config.get('fingerprint', 'chrome'))
                    public_key = settings_obj.get('publicKey', reality_config.get('publicKey', ''))
                else:
                    fingerprint = reality_config.get('fingerprint', 'chrome')
                    public_key = reality_config.get('publicKey', '')
                
                if fingerprint:
                    panel.reality_fingerprint = fingerprint
                    logger.info(f"   Fingerprint: {fingerprint}")
                if public_key:
                    panel.reality_public_key = public_key
                    logger.info(f"   Public Key: {public_key[:20]}...")
                
                # Short ID из shortIds
                # В v3 формате shortIds может быть в realitySettings.settings.shortIds
                short_ids_root = reality_config.get('shortIds') or []
                short_ids_nested = settings_obj.get('shortIds') if isinstance(settings_obj, dict) else []
                short_ids = short_ids_root or short_ids_nested or []
                short_id = short_ids[0] if short_ids else ''
                if short_id:
                    panel.reality_short_id = short_id
                    logger.info(f"   Short ID: {short_id}")
            
            # Сохраняем обновленную конфигурацию в файл
            logger.info(f"💾 Сохранение конфигурации в config.yaml...")
            self._save_config()
            logger.info(f"✅ Параметры панели {panel_id} обновлены: transport={transport}, security={security}")
            logger.info(f"📝 Конфигурация сохранена в файл config.yaml")
            
            return True
            
        except Exception as e:
            import logging
            logger = logging.getLogger(__name__)
            logger.error(f"Ошибка при извлечении параметров панели: {e}")
            return False
    
    def _save_config(self):
        """Сохраняет текущую конфигурацию в файл"""
        try:
            # ВАЖНО: Загружаем текущий config.yaml чтобы сохранить server_label
            # server_label НЕ должен изменяться программно!
            existing_config = {}
            if os.path.exists(self.config_path):
                with open(self.config_path, 'r', encoding='utf-8') as f:
                    existing_config = yaml.safe_load(f) or {}
            
            # ВАЖНО: Сохраняем server_label из существующего файла, если он там есть
            # server_label НЕ должен изменяться программно!
            existing_server_label = self.common.server_label
            if existing_config.get('common', {}).get('server_label'):
                existing_server_label = existing_config['common']['server_label']
            
            # Пересобираем словарь из объектов
            config_dict = {
                'common': {
                    'xui_bot_token': self.common.xui_bot_token,
                    'awg_bot_token': self.common.awg_bot_token,
                    'admin_ids': self.common.admin_ids,
                    'server_port': self.common.server_port,
                    'api_timeout': self.common.api_timeout,
                    'xhttp_mode': self.common.xhttp_mode,
                    'tls_fingerprint': self.common.tls_fingerprint,
                    'tls_alpn': self.common.tls_alpn,
                    'max_traffic_gb': self.common.max_traffic_gb,
                    'max_days': self.common.max_days,
                    'min_days': self.common.min_days,
                    'default_traffic_gb': self.common.default_traffic_gb,
                    'default_days': self.common.default_days,
                    'db_path': self.common.db_path,
                    'db_backup_enabled': self.common.db_backup_enabled,
                    'db_backup_interval': self.common.db_backup_interval,
                    'log_level': self.common.log_level,
                    'log_file_enabled': self.common.log_file_enabled,
                    'log_file_path': self.common.log_file_path,
                    'log_max_size_mb': self.common.log_max_size_mb,
                    'log_backup_count': self.common.log_backup_count,
                    'allow_user_dns_queries': self.common.allow_user_dns_queries,
                    # Panel Monitoring
                    'panel_monitoring_enabled': self.common.panel_monitoring_enabled,
                    'panel_check_interval': self.common.panel_check_interval,
                    'panel_failure_threshold': self.common.panel_failure_threshold,
                    'panel_check_timeout': self.common.panel_check_timeout
                },
                'default_panel': self.default_panel_id,
                'panels': {}
            }
            
            # Добавляем server_label только если он не пустой
            if existing_server_label:
                config_dict['common']['server_label'] = existing_server_label
            
            # Добавляем панели
            existing_panels = existing_config.get('panels', {})
            for panel_id, panel in self.panels.items():
                # server_address / server_ip задаются вручную и не должны затираться
                # при программном сохранении (fetch_and_update_panel_settings не трогает их).
                existing_panel = existing_panels.get(panel_id, {})
                server_address = panel.server_address or existing_panel.get('server_address', '') or ''
                server_ip = panel.server_ip or existing_panel.get('server_ip', '') or ''

                # Обновляем объект в памяти — чтобы make_panel_client читал актуальный адрес
                if server_address:
                    panel.server_address = server_address
                if server_ip:
                    panel.server_ip = server_ip

                config_dict['panels'][panel_id] = {
                    'alias': panel.alias,
                    'enabled': panel.enabled,
                    'location_label': panel.location_label,
                    'xui_version': panel.xui_version,
                    'xui_url': panel.xui_url,
                    'xui_username': panel.xui_username,
                    'xui_password': panel.xui_password,
                    'xui_api_token': panel.xui_api_token,
                    'xui_db_path': panel.xui_db_path,
                    'inbound_id': panel.inbound_id,
                    'server_address': server_address,
                    'server_ip': server_ip,
                    'transport': panel.transport,
                    'security': panel.security,
                    'tls_sni': panel.tls_sni,
                    'tls_fingerprint': panel.tls_fingerprint,
                    'reality_sni': panel.reality_sni,
                    'reality_fingerprint': panel.reality_fingerprint,
                    'reality_public_key': panel.reality_public_key or '',
                    'reality_private_key': panel.reality_private_key or '',
                    'reality_short_id': panel.reality_short_id or ''
                }
            
            # Сохраняем секцию cascades: из существующего файла без изменений
            # (бот никогда не редактирует cascades: программно — только читает)
            existing_cascades = existing_config.get('cascades')
            if existing_cascades is not None:
                config_dict['cascades'] = existing_cascades

            # Сохраняем в файл
            with open(self.config_path, 'w', encoding='utf-8') as f:
                yaml.dump(config_dict, f, default_flow_style=False, allow_unicode=True, sort_keys=False)
                
        except Exception as e:
            import logging
            logger = logging.getLogger(__name__)
            logger.error(f"Ошибка при сохранении конфигурации: {e}")
    
    async def check_panel_status(self, panel_config: PanelConfig) -> bool:
        """Проверить функциональную доступность панели через API.

        Делаем реальный API-запрос (не просто TCP/логин), чтобы отличить
        ситуацию «веб-сервер отвечает, но 3x-ui сломан» от «панель работает».

        Для v3 (Bearer Token): GET /panel/api/server/status
        Для v2 (cookie-auth):  POST /login → GET /panel/api/inbounds/list
        Считаем панель доступной только если API вернул HTTP 200 с success:true.
        """
        async def _do_check():
            base_url = panel_config.xui_url.rstrip('/')
            # connect=4 ограничивает TCP-handshake; total=6 — весь запрос
            timeout = aiohttp.ClientTimeout(total=6, connect=4)
            ssl_ctx = False  # отключаем проверку сертификата (self-signed)

            is_v3 = (
                panel_config.xui_version.startswith("3.")
                or panel_config.xui_version == "latest"
            )

            async with aiohttp.ClientSession(timeout=timeout) as session:
                if is_v3 and panel_config.xui_api_token:
                    # v3 — Bearer token, лёгкий endpoint статуса сервера
                    headers = {'Authorization': f'Bearer {panel_config.xui_api_token}'}
                    async with session.get(
                        f"{base_url}/panel/api/server/status",
                        headers=headers,
                        ssl=ssl_ctx,
                    ) as resp:
                        if resp.status != 200:
                            return False
                        try:
                            data = await resp.json(content_type=None)
                            return bool(data.get('success'))
                        except Exception:
                            return False
                else:
                    # v2 или v3 без токена — логин через cookie, затем проверка inbounds
                    cookie_jar = aiohttp.CookieJar(unsafe=True)
                    async with aiohttp.ClientSession(
                        timeout=timeout,
                        cookie_jar=cookie_jar,
                    ) as auth_session:
                        async with auth_session.post(
                            f"{base_url}/login",
                            json={
                                'username': panel_config.xui_username,
                                'password': panel_config.xui_password,
                            },
                            ssl=ssl_ctx,
                        ) as login_resp:
                            if login_resp.status != 200:
                                return False
                        # Проверяем реальный API-endpoint
                        async with auth_session.get(
                            f"{base_url}/panel/api/inbounds/list",
                            ssl=ssl_ctx,
                        ) as api_resp:
                            if api_resp.status != 200:
                                return False
                            try:
                                data = await api_resp.json(content_type=None)
                                return bool(data.get('success'))
                            except Exception:
                                return False

        try:
            # Hard-limit через asyncio на случай зависших TCP-соединений
            return await asyncio.wait_for(_do_check(), timeout=8)
        except Exception:
            return False
    
    async def check_all_panels_status(self) -> Dict[str, bool]:
        """Проверить статус всех панелей"""
        statuses = {}
        for panel_id, panel_config in self.panels.items():
            statuses[panel_id] = await self.check_panel_status(panel_config)
        return statuses


class UserDatabase:
    """База данных пользователей с поддержкой мультипанелей"""
    
    def __init__(self, db_path: str = "/app/data/awgxuibot.db", admin_ids: List[int] = None):
        self.db_path = db_path
        self.admin_ids = admin_ids or []
        self._init_db()
    
    def _init_db(self):
        """Инициализация базы данных"""
        with sqlite3.connect(self.db_path) as conn:
            # Таблица разрешенных пользователей
            conn.execute("""
                CREATE TABLE IF NOT EXISTS allowed_users (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    user_id INTEGER UNIQUE,
                    username TEXT,
                    added_by INTEGER,
                    added_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
                )
            """)
            
            # Таблица клиентов пользователей с поддержкой panel_id
            conn.execute("""
                CREATE TABLE IF NOT EXISTS user_clients (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    user_id INTEGER,
                    client_email TEXT,
                    client_uuid TEXT,
                    comment TEXT,
                    panel_id TEXT,
                    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
                )
            """)
            
            # Создаем индексы если их нет
            try:
                conn.execute("""
                    CREATE INDEX IF NOT EXISTS idx_user_clients_panel_id 
                    ON user_clients(panel_id)
                """)
                conn.execute("""
                    CREATE INDEX IF NOT EXISTS idx_user_clients_user_panel 
                    ON user_clients(user_id, panel_id)
                """)
            except sqlite3.OperationalError:
                pass  # Индексы уже существуют
            
            # Остальные таблицы
            conn.execute("""
                CREATE TABLE IF NOT EXISTS admin_settings (
                    key TEXT PRIMARY KEY,
                    value TEXT
                )
            """)
            
            # Новые таблицы с поддержкой panel_id
            conn.execute("""
                CREATE TABLE IF NOT EXISTS panel_notification_settings (
                    panel_id TEXT NOT NULL,
                    setting_name TEXT NOT NULL,
                    enabled INTEGER DEFAULT 0,
                    PRIMARY KEY (panel_id, setting_name)
                )
            """)

            conn.execute("""
                CREATE TABLE IF NOT EXISTS panel_notification_thresholds (
                    panel_id TEXT NOT NULL,
                    threshold_name TEXT NOT NULL,
                    threshold_value REAL DEFAULT 95.0,
                    PRIMARY KEY (panel_id, threshold_name)
                )
            """)

            # Старые таблицы оставляем для обратной совместимости
            conn.execute("""
                CREATE TABLE IF NOT EXISTS notification_settings (
                    setting_name TEXT PRIMARY KEY,
                    enabled INTEGER DEFAULT 0
                )
            """)
            
            conn.execute("""
                INSERT OR IGNORE INTO notification_settings (setting_name, enabled)
                VALUES ('cpu_alert', 0), ('disk_alert', 0), ('ram_alert', 0)
            """)
            
            conn.execute("""
                CREATE TABLE IF NOT EXISTS notification_thresholds (
                    threshold_name TEXT PRIMARY KEY,
                    threshold_value REAL DEFAULT 95.0
                )
            """)
            
            conn.execute("""
                INSERT OR IGNORE INTO notification_thresholds (threshold_name, threshold_value)
                VALUES ('cpu_threshold', 95.0), ('ram_threshold', 95.0), ('disk_threshold', 95.0)
            """)
            
            conn.execute("""
                CREATE TABLE IF NOT EXISTS pending_access_requests (
                    user_id INTEGER PRIMARY KEY,
                    requested_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
                )
            """)

            conn.execute("""
                CREATE TABLE IF NOT EXISTS blocked_users (
                    user_id INTEGER PRIMARY KEY,
                    blocked_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
                    blocked_by INTEGER
                )
            """)
            
            conn.execute("""
                CREATE TABLE IF NOT EXISTS user_history (
                    user_id INTEGER PRIMARY KEY,
                    first_seen TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
                    last_seen TIMESTAMP DEFAULT CURRENT_TIMESTAMP
                )
            """)

            conn.execute("""
                CREATE TABLE IF NOT EXISTS user_events (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    user_id INTEGER NOT NULL,
                    event TEXT NOT NULL,
                    created_at TIMESTAMP DEFAULT (datetime('now', 'localtime'))
                )
            """)
            conn.execute(
                "CREATE INDEX IF NOT EXISTS idx_user_events_user_id ON user_events(user_id)"
            )

            conn.execute("""
                CREATE TABLE IF NOT EXISTS panel_outages (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    panel_id TEXT NOT NULL,
                    started_at TIMESTAMP NOT NULL,
                    ended_at TIMESTAMP
                )
            """)
            conn.execute("""
                CREATE INDEX IF NOT EXISTS idx_panel_outages_panel_id
                ON panel_outages(panel_id)
            """)
            # Миграция: добавить ended_at если таблица уже существует без неё
            try:
                conn.execute("ALTER TABLE panel_outages ADD COLUMN ended_at TIMESTAMP")
            except Exception:
                pass  # колонка уже есть

            # Миграция: добавить alias в allowed_users если его нет
            try:
                conn.execute("ALTER TABLE allowed_users ADD COLUMN alias TEXT")
            except Exception:
                pass  # колонка уже есть
            
            # Добавляем главного админа
            main_admin = self.get_main_admin()
            if main_admin:
                conn.execute("""
                    INSERT OR IGNORE INTO allowed_users (user_id, username, added_by) 
                    VALUES (?, 'main_admin', ?)
                """, (main_admin, main_admin))
    
    def get_main_admin(self) -> int:
        """Получить ID главного администратора"""
        if self.admin_ids and len(self.admin_ids) > 0:
            return self.admin_ids[0]
        return 0
    
    def is_allowed(self, user_id: int) -> bool:
        """Проверить разрешен ли пользователь"""
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute("SELECT 1 FROM allowed_users WHERE user_id = ?", (user_id,))
            return cursor.fetchone() is not None
    
    def is_blocked_by_admin(self, user_id: int) -> bool:
        """Проверить заблокирован ли пользователь (глобально)"""
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute("SELECT 1 FROM blocked_users WHERE user_id = ?", (user_id,))
            return cursor.fetchone() is not None
    
    def add_user(self, user_id: int, username: str = None, added_by: int = None) -> bool:
        """Добавить пользователя"""
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "INSERT OR REPLACE INTO allowed_users (user_id, username, added_by) VALUES (?, ?, ?)",
                    (user_id, username, added_by or self.get_main_admin())
                )
                conn.execute("INSERT OR IGNORE INTO user_history (user_id) VALUES (?)", (user_id,))
                conn.execute(
                    "UPDATE user_history SET last_seen = CURRENT_TIMESTAMP WHERE user_id = ?",
                    (user_id,)
                )
            return True
        except Exception as e:
            logger.error(f"Ошибка добавления пользователя: {e}")
            return False
    
    def add_user_client(self, user_id: int, client_email: str, client_uuid: str, 
                       comment: str = None, panel_id: str = None) -> bool:
        """Добавить клиента пользователя с привязкой к панели"""
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "INSERT INTO user_clients (user_id, client_email, client_uuid, comment, panel_id) VALUES (?, ?, ?, ?, ?)",
                    (user_id, client_email, client_uuid, comment, panel_id)
                )
            return True
        except Exception as e:
            logger.error(f"Ошибка сохранения клиента: {e}")
            return False
    
    def get_user_clients(self, user_id: int, panel_id: str = None) -> list:
        """Получить клиентов пользователя (опционально с фильтром по панели)"""
        with sqlite3.connect(self.db_path) as conn:
            if panel_id:
                cursor = conn.execute(
                    "SELECT id, client_email, client_uuid, comment, panel_id, created_at FROM user_clients WHERE user_id = ? AND panel_id = ? ORDER BY created_at DESC",
                    (user_id, panel_id)
                )
            else:
                cursor = conn.execute(
                    "SELECT id, client_email, client_uuid, comment, panel_id, created_at FROM user_clients WHERE user_id = ? ORDER BY created_at DESC",
                    (user_id,)
                )
            return cursor.fetchall()
    
    def get_user_clients_by_panel(self, user_id: int) -> Dict[str, list]:
        """Получить клиентов пользователя, сгруппированных по панелям"""
        clients = self.get_user_clients(user_id)
        grouped = {}
        for client in clients:
            panel_id = client[4] or "default"  # panel_id is at index 4
            if panel_id not in grouped:
                grouped[panel_id] = []
            grouped[panel_id].append(client)
        return grouped
    
    # Остальные методы остаются без изменений
    def remove_user(self, user_id: int) -> bool:
        if user_id == self.get_main_admin():
            return False
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute("DELETE FROM allowed_users WHERE user_id = ?", (user_id,))
            return True
        except Exception as e:
            logger.error(f"Ошибка удаления пользователя: {e}")
            return False
    
    def list_users(self) -> list:
        """Возвращает список (user_id, username, added_at, alias)."""
        main_admin = self.get_main_admin()
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute(
                "SELECT user_id, username, added_at, alias FROM allowed_users WHERE user_id != ? ORDER BY added_at DESC",
                (main_admin,)
            )
            return cursor.fetchall()

    def get_user_alias(self, user_id: int) -> str:
        """Возвращает алиас пользователя или пустую строку."""
        with sqlite3.connect(self.db_path) as conn:
            row = conn.execute(
                "SELECT alias FROM allowed_users WHERE user_id = ?", (user_id,)
            ).fetchone()
        return (row[0] or '') if row else ''

    def set_user_alias(self, user_id: int, alias: str) -> None:
        """Устанавливает алиас пользователя."""
        with sqlite3.connect(self.db_path) as conn:
            conn.execute(
                "UPDATE allowed_users SET alias = ? WHERE user_id = ?",
                (alias.strip() or None, user_id)
            )
    
    def delete_user_client(self, client_id: int) -> bool:
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute("DELETE FROM user_clients WHERE id = ?", (client_id,))
            return True
        except Exception as e:
            logger.error(f"Ошибка удаления клиента: {e}")
            return False
    
    def get_all_users_clients(self) -> list:
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute("""
                SELECT uc.id, uc.user_id, u.username, uc.client_email, uc.client_uuid, uc.comment, uc.panel_id, uc.created_at 
                FROM user_clients uc
                LEFT JOIN allowed_users u ON uc.user_id = u.user_id
                ORDER BY uc.created_at DESC
            """)
            return cursor.fetchall()
    
    def get_user_count(self) -> int:
        main_admin = self.get_main_admin()
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute("SELECT COUNT(*) FROM allowed_users WHERE user_id != ?", (main_admin,))
            return cursor.fetchone()[0]
    
    def block_user(self, user_id: int, blocked_by: int) -> bool:
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "INSERT OR REPLACE INTO blocked_users (user_id, blocked_by) VALUES (?, ?)",
                    (user_id, blocked_by)
                )
            return True
        except Exception as e:
            logger.error(f"Ошибка блокировки: {e}")
            return False
    
    def unblock_user(self, user_id: int) -> bool:
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute("DELETE FROM blocked_users WHERE user_id = ?", (user_id,))
            return True
        except Exception as e:
            logger.error(f"Ошибка разблокировки: {e}")
            return False
    
    def get_notification_setting(self, setting_name: str) -> bool:
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute(
                "SELECT enabled FROM notification_settings WHERE setting_name = ?",
                (setting_name,)
            )
            result = cursor.fetchone()
            return bool(result[0]) if result else False
    
    def set_notification_setting(self, setting_name: str, enabled: bool) -> bool:
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "INSERT OR REPLACE INTO notification_settings (setting_name, enabled) VALUES (?, ?)",
                    (setting_name, 1 if enabled else 0)
                )
            return True
        except Exception as e:
            logger.error(f"Ошибка сохранения настройки уведомления: {e}")
            return False
    
    def get_all_notification_settings(self) -> dict:
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute("SELECT setting_name, enabled FROM notification_settings")
            return {row[0]: bool(row[1]) for row in cursor.fetchall()}
    
    def get_threshold(self, threshold_name: str, default: float = 95.0) -> float:
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute(
                "SELECT threshold_value FROM notification_thresholds WHERE threshold_name = ?",
                (threshold_name,)
            )
            result = cursor.fetchone()
            return float(result[0]) if result else default
    
    def set_threshold(self, threshold_name: str, value: float) -> bool:
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "INSERT OR REPLACE INTO notification_thresholds (threshold_name, threshold_value) VALUES (?, ?)",
                    (threshold_name, value)
                )
            return True
        except Exception as e:
            logger.error(f"Ошибка сохранения порога: {e}")
            return False
    
    def get_all_thresholds(self) -> dict:
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute("SELECT threshold_name, threshold_value FROM notification_thresholds")
            return {row[0]: float(row[1]) for row in cursor.fetchall()}

    # ── Per-panel notification methods ──────────────────────────────────────

    def get_panel_notification_setting(self, panel_id: str, setting_name: str) -> bool:
        """Получить настройку уведомления для конкретной панели"""
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute(
                "SELECT enabled FROM panel_notification_settings WHERE panel_id=? AND setting_name=?",
                (panel_id, setting_name)
            )
            result = cursor.fetchone()
            return bool(result[0]) if result else False

    def set_panel_notification_setting(self, panel_id: str, setting_name: str, enabled: bool) -> bool:
        """Сохранить настройку уведомления для конкретной панели"""
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "INSERT OR REPLACE INTO panel_notification_settings (panel_id, setting_name, enabled) VALUES (?,?,?)",
                    (panel_id, setting_name, 1 if enabled else 0)
                )
            return True
        except Exception as e:
            logger.error(f"Ошибка сохранения panel_notification_setting: {e}")
            return False

    def get_panel_notification_settings(self, panel_id: str) -> dict:
        """Получить все настройки уведомлений для панели"""
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute(
                "SELECT setting_name, enabled FROM panel_notification_settings WHERE panel_id=?",
                (panel_id,)
            )
            rows = {row[0]: bool(row[1]) for row in cursor.fetchall()}
        # Значения по умолчанию
        defaults = {'cpu_alert': False, 'ram_alert': False, 'disk_alert': False, 'availability_alert': False}
        defaults.update(rows)
        return defaults

    def get_panel_threshold(self, panel_id: str, threshold_name: str, default: float = 95.0) -> float:
        """Получить порог для конкретной панели"""
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute(
                "SELECT threshold_value FROM panel_notification_thresholds WHERE panel_id=? AND threshold_name=?",
                (panel_id, threshold_name)
            )
            result = cursor.fetchone()
            return float(result[0]) if result else default

    def set_panel_threshold(self, panel_id: str, threshold_name: str, value: float) -> bool:
        """Сохранить порог для конкретной панели"""
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "INSERT OR REPLACE INTO panel_notification_thresholds (panel_id, threshold_name, threshold_value) VALUES (?,?,?)",
                    (panel_id, threshold_name, value)
                )
            return True
        except Exception as e:
            logger.error(f"Ошибка сохранения panel_threshold: {e}")
            return False

    def get_panel_thresholds(self, panel_id: str) -> dict:
        """Получить все пороги для панели"""
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute(
                "SELECT threshold_name, threshold_value FROM panel_notification_thresholds WHERE panel_id=?",
                (panel_id,)
            )
            rows = {row[0]: float(row[1]) for row in cursor.fetchall()}
        defaults = {'cpu_threshold': 95.0, 'ram_threshold': 95.0, 'disk_threshold': 95.0}
        defaults.update(rows)
        return defaults

    def was_user_registered(self, user_id: int) -> bool:
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute("SELECT 1 FROM user_history WHERE user_id = ?", (user_id,))
            return cursor.fetchone() is not None

    def list_pending_requests(self) -> list:
        """Вернуть список всех ожидающих запросов [(user_id, requested_at), ...]"""
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute(
                "SELECT user_id, requested_at FROM pending_access_requests ORDER BY requested_at ASC"
            )
            return cursor.fetchall()

    def has_pending_request(self, user_id: int) -> bool:
        """Проверить есть ли ожидающий запрос на доступ от пользователя"""
        with sqlite3.connect(self.db_path) as conn:
            cursor = conn.execute("SELECT 1 FROM pending_access_requests WHERE user_id = ?", (user_id,))
            return cursor.fetchone() is not None

    def add_pending_request(self, user_id: int) -> bool:
        """Записать запрос на доступ (чтобы не дублировать)"""
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "INSERT OR IGNORE INTO pending_access_requests (user_id) VALUES (?)",
                    (user_id,)
                )
            return True
        except Exception as e:
            logger.error(f"Ошибка сохранения pending-запроса: {e}")
            return False

    def remove_pending_request(self, user_id: int) -> bool:
        """Удалить ожидающий запрос (после решения администратора)"""
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute("DELETE FROM pending_access_requests WHERE user_id = ?", (user_id,))
            return True
        except Exception as e:
            logger.error(f"Ошибка удаления pending-запроса: {e}")
            return False


    # ── История действий кандидата ──────────────────────────────────────────
    def add_user_event(self, user_id: int, event: str) -> None:
        """Записать событие в историю действий пользователя/кандидата."""
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "INSERT INTO user_events (user_id, event) VALUES (?, ?)",
                    (user_id, event),
                )
        except Exception as e:
            logger.error(f"Ошибка записи события для {user_id}: {e}")

    def get_user_events(self, user_id: int, limit: int = 20) -> list:
        """Последние события [(created_at, event), ...] в хронологическом порядке."""
        try:
            with sqlite3.connect(self.db_path) as conn:
                rows = conn.execute(
                    "SELECT created_at, event FROM user_events WHERE user_id = ? "
                    "ORDER BY id DESC LIMIT ?",
                    (user_id, limit),
                ).fetchall()
            return list(reversed(rows))
        except Exception as e:
            logger.error(f"Ошибка чтения событий для {user_id}: {e}")
            return []

    def get_admin_setting(self, key: str, default: str = "") -> str:
        """Получить произвольную настройку администратора из admin_settings."""
        with sqlite3.connect(self.db_path) as conn:
            row = conn.execute(
                "SELECT value FROM admin_settings WHERE key = ?", (key,)
            ).fetchone()
        return row[0] if row else default

    def set_admin_setting(self, key: str, value: str) -> bool:
        """Сохранить произвольную настройку администратора в admin_settings."""
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "INSERT OR REPLACE INTO admin_settings (key, value) VALUES (?, ?)",
                    (key, value),
                )
            return True
        except Exception as e:
            logger.error(f"Ошибка сохранения admin_setting '{key}': {e}")
            return False


    # ── Флаг «ожидает ссылку на оплату» ────────────────────────────────────
    def set_pay_awaiting(self, user_id: int, period_code: str) -> None:
        """Записать что кандидат подтвердил оплату и ждёт ссылку от администратора."""
        self.set_admin_setting(f"pay_awaiting_{user_id}", period_code)

    def get_pay_awaiting(self, user_id: int) -> str:
        """Вернуть period_code если кандидат ожидает ссылку, иначе ''."""
        return self.get_admin_setting(f"pay_awaiting_{user_id}", "")

    def clear_pay_awaiting(self, user_id: int) -> None:
        """Снять флаг ожидания ссылки на оплату."""
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "DELETE FROM admin_settings WHERE key = ?",
                    (f"pay_awaiting_{user_id}",),
                )
        except Exception as e:
            logger.error(f"Ошибка сброса pay_awaiting для {user_id}: {e}")

    # ── Флаг «запрос на оплату отправлен кандидату» ─────────────────────────
    def set_pay_sent(self, user_id: int) -> None:
        """Пометить что администратор уже отправил кандидату запрос на выбор периода."""
        self.set_admin_setting(f"pay_sent_{user_id}", "1")

    def get_pay_sent(self, user_id: int) -> bool:
        """True если запрос на оплату уже был отправлен кандидату."""
        return self.get_admin_setting(f"pay_sent_{user_id}", "") == "1"

    def clear_pay_sent(self, user_id: int) -> None:
        """Снять флаг отправленного запроса на оплату."""
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "DELETE FROM admin_settings WHERE key = ?",
                    (f"pay_sent_{user_id}",),
                )
        except Exception as e:
            logger.error(f"Ошибка сброса pay_sent для {user_id}: {e}")

    # ── Флаг «кандидату выдан временный ключ» ──────────────────────────────
    def set_temp_issued(self, user_id: int) -> None:
        """Запомнить, что незарегистрированному пользователю выдан временный ключ."""
        self.set_admin_setting(f"temp_issued_{user_id}", "1")

    def get_temp_issued(self, user_id: int) -> bool:
        """True если пользователю уже выдавали временный ключ (оплата ещё не запрашивалась)."""
        return self.get_admin_setting(f"temp_issued_{user_id}", "") == "1"

    def clear_temp_issued(self, user_id: int) -> None:
        """Снять флаг выданного временного ключа."""
        try:
            with sqlite3.connect(self.db_path) as conn:
                conn.execute(
                    "DELETE FROM admin_settings WHERE key = ?",
                    (f"temp_issued_{user_id}",),
                )
        except Exception as e:
            logger.error(f"Ошибка сброса temp_issued для {user_id}: {e}")

    def import_users_from_db(self, source_db_path: str) -> dict:
        """Импортировать пользователей из другой bot_users.db (слияние).

        Возвращает словарь с результатами:
          {
            'users_added': int,   # новых пользователей
            'users_skipped': int, # уже существовали
            'clients_added': int, # новых записей user_clients
            'events_added': int,  # новых записей user_events
            'errors': list[str],  # ошибки (если были)
          }
        """
        result = {'users_added': 0, 'users_skipped': 0, 'clients_added': 0, 'events_added': 0, 'errors': []}
        try:
            with sqlite3.connect(source_db_path) as src:
                # ── allowed_users ────────────────────────────────────────────
                try:
                    src_users = src.execute(
                        "SELECT user_id, username, added_by, added_at FROM allowed_users"
                    ).fetchall()
                except Exception as e:
                    result['errors'].append(f"Чтение allowed_users: {e}")
                    src_users = []

                main_admin = self.get_main_admin()
                with sqlite3.connect(self.db_path) as dst:
                    for user_id, username, added_by, added_at in src_users:
                        if user_id == main_admin:
                            result['users_skipped'] += 1
                            continue
                        existing = dst.execute(
                            "SELECT 1 FROM allowed_users WHERE user_id = ?", (user_id,)
                        ).fetchone()
                        if existing:
                            result['users_skipped'] += 1
                        else:
                            dst.execute(
                                "INSERT OR IGNORE INTO allowed_users "
                                "(user_id, username, added_by, added_at) VALUES (?, ?, ?, ?)",
                                (user_id, username, added_by or main_admin, added_at)
                            )
                            dst.execute(
                                "INSERT OR IGNORE INTO user_history (user_id) VALUES (?)", (user_id,)
                            )
                            result['users_added'] += 1

                # ── user_clients ─────────────────────────────────────────────
                try:
                    src_clients = src.execute(
                        "SELECT user_id, client_email, client_uuid, comment, panel_id, created_at "
                        "FROM user_clients"
                    ).fetchall()
                except Exception as e:
                    result['errors'].append(f"Чтение user_clients: {e}")
                    src_clients = []

                with sqlite3.connect(self.db_path) as dst:
                    for user_id, email, uuid, comment, panel_id, created_at in src_clients:
                        existing = dst.execute(
                            "SELECT 1 FROM user_clients WHERE client_uuid = ?", (uuid,)
                        ).fetchone()
                        if not existing:
                            dst.execute(
                                "INSERT INTO user_clients "
                                "(user_id, client_email, client_uuid, comment, panel_id, created_at) "
                                "VALUES (?, ?, ?, ?, ?, ?)",
                                (user_id, email, uuid, comment, panel_id, created_at)
                            )
                            result['clients_added'] += 1

                # ── user_events (история действий) ───────────────────────────
                try:
                    src_events = src.execute(
                        "SELECT user_id, event, created_at FROM user_events"
                    ).fetchall()
                except Exception:
                    src_events = []  # в старых базах таблицы нет — это не ошибка

                with sqlite3.connect(self.db_path) as dst:
                    for user_id, event, created_at in src_events:
                        existing = dst.execute(
                            "SELECT 1 FROM user_events WHERE user_id = ? AND event = ? AND created_at = ?",
                            (user_id, event, created_at)
                        ).fetchone()
                        if not existing:
                            dst.execute(
                                "INSERT INTO user_events (user_id, event, created_at) VALUES (?, ?, ?)",
                                (user_id, event, created_at)
                            )
                            result['events_added'] += 1

        except Exception as e:
            result['errors'].append(f"Общая ошибка: {e}")
        return result


class Config:
    """Главный класс конфигурации с поддержкой мультипанелей"""
    
    def __init__(self, config_path: str = "config.yaml"):
        self.config_manager = ConfigManager(config_path)
        self.common = self.config_manager.common
        self.users_db = UserDatabase(self.common.db_path, self.common.admin_ids)
        self._validate()
        
        # Создаем свойства для обратной совместимости со старым кодом
        self._setup_legacy_properties()
    
    def _setup_legacy_properties(self):
        """Создание свойств для обратной совместимости"""
        from dataclasses import dataclass
        
        # bot property - для доступа к токену и админам
        @dataclass
        class BotCompat:
            token: str
            admin_ids: list
            admin_username: str = None
        
        self.bot = BotCompat(
            token=self.common.xui_bot_token,
            admin_ids=self.common.admin_ids,
            admin_username=None
        )
        
        # xui property - параметры текущей панели
        current_panel = self.get_current_panel()
        if current_panel:
            @dataclass
            class XUICompat:
                url: str
                username: str
                password: str
                inbound_id: int
                db_path: str
                api_timeout: int
                version: str
                api_token: str
                
                def is_v2(self) -> bool:
                    """Проверка является ли версия 2.x"""
                    return self.version.startswith("2.")
                
                def is_v3(self) -> bool:
                    """Проверка является ли версия 3.x или latest"""
                    return self.version.startswith("3.") or self.version == "latest"
                
                def is_v3_new_api(self) -> bool:
                    """Проверка использует ли версия новый API v3"""
                    return self.version == "latest" or self.version.startswith("3.")
            
            self.xui = XUICompat(
                url=current_panel.xui_url,
                username=current_panel.xui_username,
                password=current_panel.xui_password,
                inbound_id=current_panel.inbound_id,
                db_path=current_panel.xui_db_path,
                api_timeout=self.common.api_timeout,
                version=current_panel.xui_version,
                api_token=current_panel.xui_api_token
            )
        
        # vpn property - параметры VPN текущей панели
        if current_panel:
            @dataclass
            class VPNCompat:
                server_address: str
                server_port: int
                transport: str
                security: str
                tls_sni: str
                tls_fingerprint: str
                tls_alpn: str
                reality_sni: str
                reality_fingerprint: str
                reality_public_key: str
                reality_short_id: str
                xhttp_mode: str
                
                def get_sni(self) -> str:
                    return self.tls_sni if self.security == "tls" else self.reality_sni
                
                def get_fingerprint(self) -> str:
                    return self.tls_fingerprint if self.security == "tls" else self.reality_fingerprint
            
            self.vpn = VPNCompat(
                server_address=current_panel.server_address,
                server_port=self.common.server_port,
                transport=current_panel.transport,
                security=current_panel.security,
                tls_sni=current_panel.tls_sni,
                tls_fingerprint=current_panel.tls_fingerprint or self.common.tls_fingerprint,
                tls_alpn=self.common.tls_alpn,
                reality_sni=current_panel.reality_sni,
                reality_fingerprint=current_panel.reality_fingerprint,
                reality_public_key=current_panel.reality_public_key,
                reality_short_id=current_panel.reality_short_id,
                xhttp_mode=self.common.xhttp_mode
            )
        
        # limits property
        @dataclass
        class LimitsCompat:
            max_traffic_gb: int
            max_days: int
            min_days: int
            default_traffic_gb: int
            default_days: int
        
        self.limits = LimitsCompat(
            max_traffic_gb=self.common.max_traffic_gb,
            max_days=self.common.max_days,
            min_days=self.common.min_days,
            default_traffic_gb=self.common.default_traffic_gb,
            default_days=self.common.default_days
        )
        
        # logging property
        @dataclass
        class LoggingCompat:
            level: str
            file_enabled: bool
            file_path: str
            max_size_mb: int
            backup_count: int
        
        self.logging = LoggingCompat(
            level=self.common.log_level,
            file_enabled=self.common.log_file_enabled,
            file_path=self.common.log_file_path,
            max_size_mb=self.common.log_max_size_mb,
            backup_count=self.common.log_backup_count
        )
        
        # panel_manager property - прямая ссылка
        self.panel_manager = self.config_manager
    
    def _validate(self):
        """Валидация конфигурации"""
        if not self.common.xui_bot_token:
            raise ValueError("XUI_BOT_TOKEN не указан")
        
        default_panel = self.config_manager.get_default_panel()
        if not default_panel:
            raise ValueError("Не найдена панель по умолчанию")
        
        if not default_panel.xui_password:
            raise ValueError("XUI_PASSWORD не указан для панели по умолчанию")
        
        if default_panel.security == "reality":
            if not default_panel.reality_public_key:
                logger.warning("⚠️ REALITY_PUBLIC_KEY не указан")
            if not default_panel.reality_short_id:
                logger.warning("⚠️ REALITY_SHORT_ID не указан")
    
    def get_current_panel(self) -> Optional[PanelConfig]:
        """Получить текущую активную панель"""
        return self.config_manager.get_default_panel()
    
    def get_panel(self, panel_id: str) -> Optional[PanelConfig]:
        """Получить панель по ID"""
        return self.config_manager.get_panel(panel_id)
    
    def get_all_panels(self) -> Dict[str, PanelConfig]:
        """Получить все панели"""
        return self.config_manager.get_all_panels()

    def get_cascade_servers(self) -> List[CascadeServerConfig]:
        """Получить список Cascade-серверов"""
        return self.config_manager.get_cascade_servers()

    def get_cascade_stubs(self) -> List[str]:
        """Получить метки незаполненных Cascade-записей"""
        return self.config_manager.get_cascade_stubs()

    def switch_panel(self, panel_id: str) -> bool:
        """Переключить текущую панель"""
        return self.config_manager.switch_default_panel(panel_id)
    
    def is_admin(self, user_id: int) -> bool:
        """Проверить является ли пользователь админом"""
        return user_id in self.common.admin_ids
    
    def refresh_vpn_config(self):
        """Обновляет VPN конфигурацию из текущей панели"""
        from dataclasses import dataclass
        
        current_panel = self.config_manager.get_default_panel()
        if not current_panel:
            return
        
        @dataclass
        class VPNCompat:
            server_address: str
            server_port: int
            transport: str
            security: str
            tls_sni: str
            tls_fingerprint: str
            tls_alpn: str
            reality_sni: str
            reality_fingerprint: str
            reality_public_key: str
            reality_short_id: str
            xhttp_mode: str
            
            def get_sni(self) -> str:
                return self.tls_sni if self.security == "tls" else self.reality_sni
            
            def get_fingerprint(self) -> str:
                return self.tls_fingerprint if self.security == "tls" else self.reality_fingerprint
        
        self.vpn = VPNCompat(
            server_address=current_panel.server_address,
            server_port=self.common.server_port,
            transport=current_panel.transport,
            security=current_panel.security,
            tls_sni=current_panel.tls_sni,
            tls_fingerprint=current_panel.tls_fingerprint or self.common.tls_fingerprint,
            tls_alpn=self.common.tls_alpn,
            reality_sni=current_panel.reality_sni,
            reality_fingerprint=current_panel.reality_fingerprint,
            reality_public_key=current_panel.reality_public_key,
            reality_short_id=current_panel.reality_short_id,
            xhttp_mode=self.common.xhttp_mode
        )
    def reload_config(self):
        """Перезагрузить конфигурацию из YAML файла и обновить все зависимости"""
        logger.info("🔄 Перезагрузка конфигурации Config...")
        
        # Перезагружаем config_manager
        self.config_manager.reload_config()
        
        # Обновляем ссылку на common
        self.common = self.config_manager.common
        
        # Обновляем legacy properties для обратной совместимости
        self._setup_legacy_properties()
        
        # Обновляем VPN конфигурацию
        self.refresh_vpn_config()
        
        logger.info("✅ Конфигурация Config успешно перезагружена")
    
    
    def is_allowed(self, user_id: int) -> bool:
        """Проверить разрешен ли пользователь"""
        return self.users_db.is_allowed(user_id)
    
    def display(self) -> str:
        """Отобразить текущую конфигурацию"""
        current_panel = self.get_current_panel()
        user_count = self.users_db.get_user_count()
        
        if not current_panel:
            return "❌ Панель не настроена"
        
        return f"""
📋 <b>Конфигурация бота:</b>

<b>Telegram Bot:</b>
• Admin IDs: {', '.join(map(str, self.common.admin_ids))}
• Разрешено пользователей: {user_count}

<b>Текущая панель: {current_panel.alias}</b>
• URL: {current_panel.xui_url}
• Inbound ID: {current_panel.inbound_id}
• Версия: {current_panel.xui_version}

<b>VPN Settings:</b>
• Server: {current_panel.server_address}:{self.common.server_port}
• Security: {current_panel.security}
• Transport: {current_panel.transport}
• SNI: {current_panel.get_sni()}
• Fingerprint: {current_panel.get_fingerprint()}

<b>Limits:</b>
• Max Traffic: {self.common.max_traffic_gb} GB
• Max Days: {self.common.max_days}
• Default Traffic: {self.common.default_traffic_gb} GB
• Default Days: {self.common.default_days}

<b>Всего панелей:</b> {len(self.config_manager.panels)}
"""


# Создаем глобальный экземпляр конфигурации
config = Config()

# Made with Bob
