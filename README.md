# musik-plugin-yandex

Отдельный плагин Яндекс Музыки для [протокола плагинов musik v1](https://github.com/torwin-job/musik/blob/main/sdk/plugin/v1/README.md). Не входит в образы musik и не является зависимостью сервера. Администратор ставит manifest и executable сам.

Плагин умеет `library.search` и `library.import_url`: поиск треков и импорт трека, альбома или исполнителя в библиотеку. Дальше работает обычный musik (`full_rescan`).

Вход — через CLI плагина (`auth-start`, `auth-poll`, `auth-token`) либо файл `token` рядом с executable (права `0600`). Токен не пишется в manifest и не попадает в URL. Ключ подписи скачивания публичный: это ключ официального десктопного клиента Яндекс Музыки для Windows. Плагин подставляет его сам. Своё значение можно задать переменной `MUSIK_YANDEX_DESKTOP_SIGN_KEY`.

```dotenv
MUSIK_YANDEX_DESKTOP_SIGN_KEY=kzqU4XhfCaY6B6JTHODeq5
```

## Сборка и установка

Нужны Go 1.25+ и ffmpeg (для тегов и обложки; образ player уже содержит ffmpeg).

```bash
cd /path/to/musik-plugin-yandex
make install PLUGINS_DIR="${MUSIK_PLUGIN_DIRS:-$HOME/.local/share/musik/plugins}"
```

`make install` собирает `yandex-plugin`, копирует его в `PLUGINS_DIR` и пишет `yandex.json` с абсолютным путём. Повторный запуск не затирает manifest без `FORCE=1`. Плеер нужно перезапустить.

Вручную:

```bash
go build -o yandex-plugin ./cmd/yandex-plugin
./yandex-plugin describe   # одна строка JSON, код 0
```

Рядом с executable создайте файл `token` с OAuth-токеном. Ключ подписи уже встроен; переменная окружения нужна только чтобы подменить публичное значение.

### Переменные

| Переменная | Назначение |
| --- | --- |
| `MUSIK_YANDEX_TOKEN_FILE` | путь к токену (по умолчанию `token` рядом с binary) |
| `MUSIK_YANDEX_DESKTOP_SIGN_KEY` | ключ подписи get-file-info. По умолчанию публичный ключ десктопного клиента: `kzqU4XhfCaY6B6JTHODeq5` |
| `MUSIK_YANDEX_QUALITY` | `lossless` (по умолчанию), `hq`, `nq` |
| `MUSIK_YANDEX_API_URL` | совместимый API proxy |
| `MUSIK_FFMPEG` | путь к ffmpeg |

### Docker и сервер

Соберите binary и положите его вместе с `plugins/yandex.json` в каталог, смонтированный в плеер как `/plugins`. В этом JSON путь уже контейнерный: `/plugins/yandex-plugin`. `make install` для Docker не подходит: он записывает путь хоста. Токен — файл `/plugins/token` с правами `0600`.

```bash
go build -o yandex-plugin ./cmd/yandex-plugin
install -m 755 yandex-plugin /opt/musik/data/plugins/yandex-plugin
install -m 644 plugins/yandex.json /opt/musik/data/plugins/yandex.json
install -m 600 token /opt/musik/data/plugins/token
```

После этого перезапустите только player, чтобы он перечитал каталог плагинов и переменные окружения. Ключ подписи можно не задавать.

## Импорт через API

`POST /api/plugins/yandex/import` с телом `{"url": "…"}`. Подходят ссылки `music.yandex.ru` (и соседние зоны) на трек, альбом и исполнителя. Файлы пишутся в `imports/yandex` (или в `dest_dir` из протокола), затем плеер ставит `full_rescan`.

## Источник

Код клиента и загрузчика вынесен из черновика PR в musik и переписан как отдельный Go-модуль без импортов `github.com/torwin-job/musik/...`. Снимок исходников до правки лежит в `upstream/` только как справка.
