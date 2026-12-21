# Conti Driver

Conti Driver даёт доступ к рабочему окружению OpenCode из браузера. Один контейнер обслуживает React-панель, запускает Go-шлюз, исполнитель ручных команд и OpenCode. По умолчанию образ собирается с OpenCode 2.5.1, версию можно задать при сборке через `OPENCODE_VERSION`. В панели можно управлять провайдерами и сессиями, просматривать статистику контейнера и журнал команд, согласовывать Git push. Вход доступен одной учётной записи администратора.

## Локальный запуск

Нужны Docker Engine, плагин `docker compose` и OpenSSL. Образ собирается для `amd64` и `arm64`.

```bash
bash deploy/init-local.sh
docker compose up -d --build --wait
docker compose ps
```

Откройте [панель](http://localhost:8080). При первой инициализации скрипт создаёт учётную запись `test` со случайным паролем в `local/beta-user.env`, а также внутренний пароль OpenCode и JWT-ключ. После входа пароль панели можно изменить в настройках. Сессии входа сбрасываются при перезапуске шлюза.

Нативный OpenCode открывается из панели на `http://localhost:8082`. Go-шлюз защищает API панели и интерфейс OpenCode с помощью JWT в HttpOnly-cookie. Используйте одно имя хоста для панели и OpenCode, чтобы браузер передавал cookie обоим интерфейсам. Внутренний порт OpenCode `4096` доступен по loopback внутри контейнера. Docker публикует порты шлюза только на loopback хоста.

На панели переключатель OpenCode запускает или останавливает его внутри контейнера. Выбранное состояние сохраняется в томе `beta-runs`. Кнопка «Перезагрузить OpenCode» заменяет процесс OpenCode, сохраняя сессию входа в Conti. Она доступна и после сбоя процесса, если OpenCode всё ещё включён. При ошибке нажмите «Посмотреть причину» рядом со статусом OpenCode. Проверка здоровья в `compose.yaml` обращается к исполнителю команд через Unix-сокет. Готовность OpenCode отображается отдельно в панели, а ручные команды доступны и при выключенном OpenCode.

## Переход с Alpha и Beta

Остановите ручные и агентские задачи, сделайте резервную копию томов и выполните `docker compose up -d --build --wait --remove-orphans` из того же каталога проекта. Compose подключит прежние тома Beta и том пользовательских настроек. Тома Alpha хранят его проекты, историю и журналы. Перед переносом нужных проектов сделайте копии, а Git worktree переносите вместе с основным репозиторием и проверяйте их пути. Автоматического объединения каталогов и баз Alpha и Beta нет.

Исходящий прокси на VPS запускается отдельной службой хоста. Настройка Happ описана в разделе [Happ на VPS](#happ-на-vps). Конфигурация Mihomo сохранена как вариант развёртывания.

## Настройки пользователя

В верхней строке панели есть кнопка **Настройки**. Здесь редактируется список провайдеров. Статус «Синхронизирован» означает, что исполнитель применил сохранённую версию настроек. При выключенном OpenCode новые настройки будут загружены на следующем запуске.

В разделе **Смена пароля** введите текущий пароль и дважды новый. Контейнер хранит хеш нового пароля в томе `user-settings`. После смены пароля текущая сессия продолжает работать, остальные сессии входа закрываются. `BETA_PASSWORD` используется для первоначального входа, пока для этой учётной записи в томе нет сохранённого пароля.

1. Нажмите «Добавить провайдера». Задайте имя, ID, базовый URL API, например `https://api.example.com/v1`, и API-ключ.
2. Выберите протокол **Chat Completions** или **Responses API** в зависимости от провайдера.
3. Для каждой модели укажите ID в OpenCode, точный ID в API, имя и лимиты токенов. Отметьте поддержку инструментов и изображений. Поле JSON принимает дополнительные параметры модели OpenCode, например `settings`, `variants`, `cost` и расширенные `capabilities`.
4. Сохраните настройки и дождитесь синхронизации контейнера. Нативный OpenCode использует ID `conti-<id провайдера>` для пользовательских провайдеров. Для провайдера с ID `routerai` сохраняется `routerai`.

Панель показывает, что ключ сохранён, и не возвращает его в ответах своего API. Чтобы заменить ключ, заполните поле заново. При изменении базового URL требуется повторно указать ключ, поскольку запросы пойдут на другой сервер. OpenCode получает копию ключа в файле с правами `0640` в отдельном томе контейнера. Его пользователь должен иметь доступ к ключу, чтобы отправлять запросы к модели. [Параметры провайдеров OpenCode](https://opencode.ai/docs/providers/) · [Параметры моделей](https://opencode.ai/docs/models/)

Образ содержит [базовый конфиг OpenCode](deploy/opencode.json) и [шаблон RouterAI](deploy/routerai.json) с моделью **DeepSeek V4.1 Flash 1017**. Чтобы при старте автоматически заполнить настройки панели, задайте `ROUTERAI_API_KEY` в `local/beta-provider.env` и пересоздайте контейнер. Этот файл исключён из Git и сборки образа. Шлюз импортирует RouterAI один раз для каждого тома настроек. Дальнейшие правки, включая замену ключа, сохраняются через панель.

Исполнитель собирает из базового конфига и настроек панели файл `/var/lib/conti-opencode/opencode.json`. OpenCode использует его через `OPENCODE_CONFIG`. Предустановленная модель сохраняет ID `routerai/deepseek-v4.1-flash-1017`, а RouterAI получает ID `deepseek/deepseek-v4.1-flash-1017`. [Модель в каталоге RouterAI](https://routerai.ru/models/deepseek/deepseek-v4.1-flash-1017)

### Пример настройки провайдера и модели

Значения условные. Возьмите адрес, ключ, точный ID модели и лимиты у своего провайдера.

| Поле                   | Пример                                                     |
| ---------------------- | ---------------------------------------------------------- |
| Имя и ID провайдера    | `Мой API` и `my-api`                                       |
| Базовый URL API        | `https://api.example.com/v1`                               |
| API-ключ               | Ключ, выданный провайдером                                 |
| Протокол               | **Chat Completions**, если его поддерживает API провайдера |
| ID модели в OpenCode   | `coder`                                                    |
| ID модели в API        | `org/model`                                                |
| Отображаемое имя       | `Модель для кода`                                          |
| Контекст, вход и выход | `32768`, `24576` и `8192` токенов                          |

После сохранения и синхронизации OpenCode покажет модель `conti-my-api/coder`. В запрос к провайдеру уйдёт ID `org/model`.

### Ошибка «Проверьте ID и лимиты модели»

Это сообщение локальной проверки настроек. Сверьте поля модели, указанной в ошибке.

- **ID модели в OpenCode** должен быть уникален в списке моделей этого провайдера. Длина ID — от 1 до 63 символов. Используйте строчные латинские буквы, цифры, точку, дефис и `_`. Первый символ — буква или цифра. Пробелы и слеши в этом поле недопустимы.
- **ID модели в API** обязателен и ограничен 300 байтами. Здесь допустим слеш, если он входит в ID у провайдера, как в `org/model`. Отображаемое имя можно оставить пустым. Если оно задано, лимит составляет 200 байт.
- **Контекст и выход** должны быть положительными целыми числами. Выход не может превышать контекст. Например, контекст `4096` и выход `8192` не пройдут проверку.
- **Вход** можно оставить пустым. Указанный лимит ввода должен быть целым положительным числом и не может превышать контекст.

## Инструкции OpenCode

Помещайте общие инструкции в `opencode-instructions/*.md`. Conti объединяет файлы по имени в порядке `LC_ALL=C` побайтно, без заголовков и разделителей. Добавьте перевод строки в конце исходного файла, если он должен отделяться от следующего. Собранный Markdown доступен для чтения в разделе **Настройки → Инструкции OpenCode**.

Compose монтирует каталог только для чтения. При запуске контейнера Conti записывает результат в `~/.config/opencode/AGENTS.md` для `conti` и `root`. Кнопка «Перезагрузить OpenCode» обновляет файл для `conti` перед запуском процесса. OpenCode также загружает инструкции проектов. Ранее сохранённые тексты остаются в SQLite. [Правила загрузки инструкций OpenCode](https://opencode.ai/docs/instructions/)

## Ручные команды и Git

- Исполнитель запускает команды из абсолютного рабочего каталога, по умолчанию `/workspace`. Выберите `conti` или `root` внутри контейнера. OpenCode работает от `conti`. У обоих пользователей есть каталог `~/default`.
- Вывод доступен во время выполнения и после закрытия вкладки. Из истории можно открыть консоль, посмотреть код выхода или остановить команду. После остановки контейнера незавершённый запуск отображается как прерванный.
- Для параллельной работы над одним репозиторием создавайте отдельный Git worktree на задачу. Нативный интерфейс OpenCode поддерживает создание, возобновление и переименование сессий. Панель также может удалять выбранные сессии с подтверждением.

Для согласования agent push задайте цели в `local/beta-remotes.json`, например `{"demo":"ssh://git@github.com/OWNER/REPOSITORY.git"}`, и пересоздайте сервис. Доступ на запись храните в `/root/.ssh` с проверенным `known_hosts` или в `/root/.git-credentials` с правами `0600`. У пользователя `conti` должен быть доступ на чтение. Из репозитория агент вызывает `conti request-push demo review/task-a`. Раздел «Согласования Git» виден, пока есть ожидающие запросы. В панели оператор проверяет назначение, ветку и SHA. После подтверждения исполнитель отправляет зафиксированный коммит из проверенного bundle во временном репозитории. Git отклоняет non-fast-forward обновления.

Для чтения приватных репозиториев через GitHub положите fine-grained PAT с `Contents: Read-only` в `local/github-token` и запустите `docker compose up -d --build --force-recreate`. Основной Compose-файл монтирует исходный файл только для чтения. При старте контейнер копирует непустой токен в `/run/conti-github/token`, откуда `gh` и Git по HTTPS подхватывают его для пользователя `conti`. Учётные данные с правом записи у агента позволят ему писать в GitHub напрямую через API.

## Данные и лимиты

| Том             | Данные                                                                         |
| --------------- | ------------------------------------------------------------------------------ |
| `user-settings` | Настройки панели и ключи провайдеров в SQLite                                  |
| `beta-projects` | Проекты и worktree в `/workspace`                                              |
| `beta-agent`    | Домашний каталог `conti` и история OpenCode                                    |
| `beta-config`   | Конфигурация, инструкции и управляемые ключи OpenCode                          |
| `beta-runs`     | История команд, вывод, ожидающие Git bundle и состояние переключателя OpenCode |
| `beta-root`     | Домашний каталог администратора контейнера                                     |

Тома переживают пересоздание контейнера. Пакеты, установленные в системные каталоги работающего контейнера, сохраняются при его перезапуске и теряются при пересоздании. Резервные копии томов могут содержать ключи. Храните их вместе с файлами `local/` вне Git.

| Ресурс | Переменная в `.env` | По умолчанию | VPS `907620.cloud4box.ru` |
| ------ | --------------------- | ------------ | ------------------------- |
| CPU | `CONTI_CPUS` | 0,75 ядра | 0,75 ядра |
| RAM | `CONTI_MEMORY` | 480 МиБ | 768 МиБ |
| RAM и swap суммарно | `CONTI_MEMORY_SWAP` | 640 МиБ | 1024 МиБ |
| Процессы | `CONTI_PIDS` | 256 | 256 |

Подкачка доступна при наличии swap на хосте. На VPS лимит подняли после того, как OpenCode при 480 МиБ RAM стал ждать чтения из swap. В этот момент запросы списка моделей и потока событий истекали по тайм-ауту, а отправленные сообщения оставались в `Pending`. После повышения лимита проверили загрузку списков моделей и провайдеров и открытие потока событий. Docker может показывать `healthy` во время такого сбоя, поскольку его проверка обращается к исполнителю ручных команд. Статус OpenCode смотрите отдельно в панели.

## VPS и HTTPS

Соберите образ вне VPS и доставьте его через `docker save` / `docker load` или реестр. На VPS разместите Compose-файлы, каталоги `deploy/` и `opencode-instructions/` из той же версии проекта, выполните `bash deploy/init-local.sh` и настройте `.env` для своего домена. Если образ имеет тег, отличный от `conti-driver:local`, задайте `CONTI_IMAGE` в `.env`.

```dotenv
PUBLIC_HOST=driver.example.com
PUBLIC_SCHEME=https
PANEL_PORT=443
BETA_PORT=8443
OPENCODE_ORIGIN=https://driver.example.com:8443
```

Включите Docker при загрузке (`systemctl enable --now docker`) и запустите `docker compose up -d --no-build --wait`. Политика `restart: unless-stopped` восстанавливает работавший контейнер при старте Docker. Если контейнер остановили вручную, запустите его через `docker compose up -d --no-build`.

По умолчанию Nginx обращается к `127.0.0.1:8080` для панели и `127.0.0.1:8082` для OpenCode. Если меняете эти порты, задайте `PANEL_BIND_PORT` и `BETA_BIND_PORT` и обновите upstream Nginx.

Установите Nginx и Certbot на хост, откройте TCP 80, 443 и 8443 и направьте DNS на VPS. Для первой выдачи сертификата включите только HTTP-блок из [шаблона Nginx](deploy/nginx.conf), подставив домен вместо `CONTI_HOST`. Создайте каталог `/var/www/conti-acme`, проверьте `nginx -t` и перечитайте конфигурацию. Затем выполните `certbot certonly --webroot -w /var/www/conti-acme -d driver.example.com`.

После выдачи сертификата включите полную конфигурацию из шаблона, выполните `nginx -t` и `systemctl reload nginx`. Для обновления сертификата настройте таймер Certbot и deploy hook для перезагрузки конфигурации Nginx. Шаблон поддерживает потоки OpenCode и WebSocket. [Документация Certbot](https://eff-certbot.readthedocs.io/en/stable/using.html)

При локальной проверке с собственным сертификатом можно использовать `compose.tls.yaml`. Сохраните сертификат как `local/tls/cert.pem`, ключ как `local/tls/key.pem` и дайте UID 10001 доступ на чтение обоих файлов. Задайте `PUBLIC_SCHEME=https` и запустите `docker compose -f compose.yaml -f compose.tls.yaml up -d --build --wait`. При стандартных портах панель откроется на `https://localhost:8080`, а OpenCode на `https://localhost:8082`.

### Публикация сайта из контейнера

Запустите веб-сервер внутри Conti Driver на `0.0.0.0:3000`. Команда `conti network` выводит публичное имя хоста, внутренние IP контейнера, адреса проброса портов и URL для браузера. Команда `conti network --preview-url` печатает базовый адрес сайта. С хоста эти же команды можно вызвать через Compose.

```bash
docker compose exec -T -u conti conti conti network
docker compose exec -T -u conti conti conti network --preview-url
```

При локальном запуске базовый адрес по умолчанию — `http://localhost:13000/`, на VPS — `https://907620.cloud4box.ru:8444/`. Агент проверяет сайт и отправляет ссылку на нужную страницу. После перезапуска контейнера запустите процесс сайта снова. [Инструкция для OpenCode](opencode-instructions/SITES.md)

На VPS откройте TCP 8444 и подключите [шаблон Nginx](deploy/nginx-preview.conf) рядом с основной конфигурацией Conti Driver. Подставьте имя домена вместо `CONTI_HOST`, проверьте `nginx -t` и перезагрузите Nginx. Compose публикует порт сайта на `127.0.0.1:13000`. Если задаёте другой `PREVIEW_BIND_PORT`, укажите тот же порт в upstream Nginx. При изменении публичного порта или схемы сайта задайте в `.env` соответствующие `PREVIEW_PUBLIC_PORT` и `PREVIEW_PUBLIC_SCHEME`. Публичный адрес доступен без входа в Conti Driver. На этом адресе прокси отключает передачу HTTP cookies.

### Управление Docker из панели

Разместите полный каталог исходников в `/opt/conti-driver` на VPS. Каталог проекта, файлы Compose и `.env` должны быть под контролем администратора хоста. Добавьте `compose.docker-control.yaml` в список `COMPOSE_FILE` в `.env`. Если на VPS настроен Happ, сохраните в списке `compose.happ.yaml` и используемые дополнения. Например, для Happ и контроллера Docker задайте `COMPOSE_FILE=compose.yaml:compose.happ.yaml:compose.docker-control.yaml`. Уберите временные монтирования бинарника и фронтенда из активного списка Compose-файлов при переходе на полноценный образ.

```bash
sudo install -D -m 0755 deploy/conti-docker-control /usr/local/libexec/conti-docker-control
sudo install -m 0644 deploy/conti-docker-control.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now conti-docker-control.service
docker compose config --quiet
docker compose up -d --build --wait
```

Контроллер выполняет фиксированные команды Compose для сервиса `conti` через Unix-сокет. Кнопка перезапуска использует текущий контейнер. Кнопка пересборки сначала собирает образ, затем пересоздаёт контейнер и ждёт проверки здоровья. При ошибке сборки прежний контейнер продолжает работать. Результат операции хранится на хосте в `/var/lib/conti-docker-control/status.json` и доступен после повторного входа. Для диагностики смотрите `journalctl -u conti-docker-control.service`.

Кнопка **Статистика** открывает в новой вкладке графики CPU, RAM с учётом файлового кэша и числа процессов за последние 5 минут. Контроллер снимает показания раз в 5 секунд и хранит историю в памяти на хосте.

Чтобы изменить лимиты CPU, RAM, RAM вместе с подкачкой или число процессов, заполните поля **Лимиты** и нажмите **Применить и пересоздать**. Контроллер пересоздаст контейнер с текущим образом. Запущенные задачи прервутся, и после запуска потребуется снова войти в панель.

После успешной проверки здоровья контроллер запишет новые значения в блок `# Conti Driver resource limits` в конце `.env`. Если применение завершится ошибкой, контроллер попробует поднять контейнер с сохранённой конфигурацией. Чтобы изменить лимиты вручную после использования панели, правьте значения в этом блоке и выполните `docker compose up -d --no-build --wait conti`.

При обновлении существующего развёртывания установите новую версию скрипта контроллера по инструкции выше и выполните `sudo systemctl restart conti-docker-control.service`. Для панели также нужен образ, собранный из обновлённых исходников.

Панель каждые 30 секунд проверяет доступность API OpenAI из контейнера запросом к `/v1/models` без ключа. HTTP 401 подтверждает доступность API. При отказе панель показывает код HTTP, при ошибке соединения отображает отдельное сообщение.

## Happ на VPS

Happ Desktop запускается от пользователя `conti-happ` в отдельном сеансе Xvfb. В режиме **Proxy** он предоставляет SOCKS5 по адресу `127.0.0.1:10808`. Служба `conti-happ-egress.service` использует redsocks и nftables, чтобы направлять туда TCP-соединения из IPv4-сети `conti-driver_default` к внешним адресам на портах 80, 443, 8080 и 8443. DNS, UDP и обращения к локальным адресам идут по своим обычным маршрутам. SSH и маршруты самого VPS продолжают работать через обычный шлюз. [Параметры локального прокси Happ](https://github.com/HappDev/happ_su/blob/main/faq/local-network-connections.md)

1. Установите [Happ Desktop для Ubuntu](https://github.com/Happ-proxy/happ-desktop/releases) и пакеты `xvfb`, `xauth`, `dbus-x11`, `openbox`, `libopengl0`, `libegl1`, `nftables` и `redsocks`. Выполните `sudo systemctl disable --now redsocks.service`. Для Conti Driver используется отдельный экземпляр с настройками его Docker-моста.
2. Создайте системного пользователя командой `sudo useradd --system --user-group --home-dir /var/lib/conti-happ --shell /usr/sbin/nologin conti-happ`, если его ещё нет. Установите файлы `conti-happ-session` и `conti-happ-network` из `deploy/happ/` в `/usr/local/libexec/` с правами `0755`, а оба файла `.service` в `/etc/systemd/system/` с правами `0644`. Перечитайте службы командой `sudo systemctl daemon-reload`.
3. Включите `happd.service` из пакета Happ и запустите `conti-happ.service`. Добавьте подписку через интерфейс Happ в сеансе Xvfb `:94`. Файл авторизации X11 находится в `/run/conti-happ/Xauthority`. Выберите работающий узел и включите режим **Proxy** с SOCKS5 на порту 10808. В расширенных настройках выключите **TUN** и **Allow connection from LAN**. В меню подписки откройте **Settings → Connect on open** и выберите **Last used**. Профиль хранится в `/var/lib/conti-happ`. Храните ссылки подписок вне Git.
4. Проверьте подключение через `curl --proxy socks5h://127.0.0.1:10808 https://api.openai.com/v1/models`. Для API без ключа ожидается HTTP `401`. Если установлен Mihomo, отключите его командой `sudo systemctl disable --now conti-mihomo.service`. Включите автозапуск через `sudo systemctl enable --now happd.service conti-happ.service conti-happ-egress.service` и проверьте маршрут из контейнера командой `docker compose exec -T conti curl --noproxy '*' -sS -w '\nHTTP %{http_code}\n' https://api.openai.com/v1/models`. После пересоздания Docker-сети перезапустите `conti-happ-egress.service`.

### Переключение подписок из панели

Контроллер использует отдельный экземпляр Happ для Conti Driver. При смене он останавливает прежнее подключение, заменяет базу подписок этого экземпляра, импортирует выбранную ссылку и проверяет доступ к API OpenAI через SOCKS5. При сбое он восстанавливает прежнюю базу и настройки подключения.

Поместите файлы `happ-subscription-egor.url` и `happ-subscription-v2.url` в каталог `/etc/conti-happ-subscriptions` на VPS. Дайте каталогу права `0700`, а файлам — `0600` с владельцем `root`. В каждом файле должна быть одна HTTPS-ссылка.

Установите контроллер и включите его службу перед запуском Compose.

```bash
sudo install -m 0755 deploy/happ/conti-happ-control /usr/local/libexec/
sudo install -m 0644 deploy/happ/conti-happ-control.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now conti-happ-control.service
docker compose -f compose.yaml -f compose.happ.yaml up -d --build --wait
```

Откройте **Настройки → Подписка Happ**, выберите **Egor** или **V2** и нажмите **Переключить**. На время операции текущие соединения через Happ могут прерваться.

## Mihomo на VPS

Mihomo можно использовать как альтернативу Happ. Перед переключением отключите `conti-happ-egress.service`, если он установлен, чтобы при следующей загрузке маршрутизацией управляла одна служба.

Mihomo запускается один раз на VPS как служба `conti-mihomo.service`. Правила nftables перенаправляют в неё TCP-соединения на порты 80, 443, 8080 и 8443 из IPv4-сети `conti-driver_default`. Приложения внутри контейнера используют обычные URL. DNS, UDP и обращения к локальным адресам идут по своим обычным маршрутам. При пересоздании Docker-сети проверьте IP шлюза и перезапустите службу, чтобы она перечитала имя моста. [Документация Mihomo о перенаправлении TCP](https://wiki.metacubex.one/en/config/inbound/listeners/redirect/)

1. Скачайте сборку для архитектуры VPS из [релизов Mihomo](https://github.com/MetaCubeX/mihomo/releases), сверьте опубликованный SHA-256 и установите бинарник как `/usr/local/bin/mihomo`. На хосте нужны Docker, systemd и nftables.
2. Выполните из каталога проекта на VPS:

   ```bash
   getent passwd conti-mihomo >/dev/null ||
     sudo useradd --system --user-group --home-dir /var/lib/conti-mihomo --shell /usr/sbin/nologin conti-mihomo
   sudo install -d -m 0750 -o root -g conti-mihomo /etc/conti-mihomo
   sudo install -d -m 0755 /usr/local/libexec
   sudo install -m 0755 deploy/mihomo/conti-mihomo-network /usr/local/libexec/conti-mihomo-network
   sudo install -m 0644 deploy/mihomo/conti-mihomo.service /etc/systemd/system/
   sudo test -e /etc/conti-mihomo/config.yaml ||
     sudo install -m 0640 -o root -g conti-mihomo deploy/mihomo/config.example.yaml /etc/conti-mihomo/config.yaml
   ```

3. Проверьте адрес шлюза командой `docker network inspect --format '{{range .IPAM.Config}}{{.Gateway}}{{end}}' conti-driver_default` и укажите этот IPv4-адрес в поле `listeners[].listen` файла `/etc/conti-mihomo/config.yaml`. Добавьте разрешённый исходящий узел в `proxies` или совместимую подписку в `proxy-providers` и укажите его в группе `OpenAI` вместо `DIRECT`. В шаблоне `DIRECT` проверяет прохождение трафика через Mihomo с публичного IP VPS. Храните доступы только в конфигурации на VPS. [Документация Mihomo о провайдерах прокси](https://wiki.metacubex.one/en/example/conf/)

   Если подписка выдаёт настройки только приложению Happ с HWID, экспортируйте нужный узел через меню «Поделиться», если подписка разрешает экспорт. Для Mihomo подойдёт ссылка на узел или экспортированный JSON, из которого можно перенести параметры подключения. Если экспорт недоступен, запросите у провайдера конфигурацию для Mihomo. [Инструкция Happ по экспорту](https://www.happ.su/main/ru/faq/podelitsya-konfiguraciei)

4. Включите службу и проверьте маршрут из контейнера:

   ```bash
   sudo systemctl daemon-reload
   sudo systemctl enable --now conti-mihomo.service
   docker compose exec -T conti curl --noproxy '*' -sS --max-time 15 \
     -w '\nHTTP %{http_code}\n' https://api.openai.com/v1/models
   sudo journalctl -u conti-mihomo.service -n 20 --no-pager
   ```

   Ответ `401` с ошибкой об отсутствующем API-ключе подтверждает доступ к API без передачи ключа. Ответ `403 unsupported_country_region_territory` означает, что OpenAI отклонил запрос с адреса выбранного исходящего узла. После изменения конфига выполните `sudo systemctl restart conti-mihomo.service`.

## Настройка деплоя через GitHub Actions

Workflow требуется добавить в `.github/workflows/`.

1. Создайте GitHub Environment `production`. Добавьте переменные `DEPLOY_HOST` и `DEPLOY_USER`, секрет `DEPLOY_SSH_KEY` и проверенную запись хоста `DEPLOY_KNOWN_HOSTS`. На VPS установите публичный ключ отдельной учётной записи деплоя с ограничением на команду обновления Conti Driver. Доступ к Docker эквивалентен доступу root.
2. В workflow запускайте `go test ./...` и сборку Linux-образа. Публикуйте его в GHCR по SHA коммита, выдав задаче `contents: read` и `packages: write`. Для публичного образа VPS сможет скачать его анонимно. Для приватного войдите на VPS в GHCR с отдельным токеном `read:packages`. [GitHub Actions и GHCR](https://docs.github.com/en/actions/tutorials/publish-packages/publish-docker-images)
3. Через SSH передавайте серверной команде точный тег или digest и обновляйте Compose с `CONTI_IMAGE`, `docker compose pull` и `docker compose up -d --no-build --wait`. Сериализуйте производственный деплой через `concurrency` и сохраните ссылку на предыдущий образ для отката. Пароли приложения и настройки провайдеров остаются на VPS.

## Проверки

```bash
go test ./...
npm --prefix frontend ci
npm --prefix frontend run build
docker compose config --quiet
docker compose up -d --build --wait
```
