# qgrep

Распределённый grep на Go. Один файл сканируется параллельно несколькими
воркер-процессами, которые голосуют за результат: каждый чанк
отправляется N воркерам, и координатор принимает ответ, только если
большинство (N/2+1) реплик согласилось побайтово. Расходящиеся или
упавшие воркеры автоматически заменяются из пула.

## Установка

```bash
make build          # собирает ./bin/qgrep
```

## Использование

У `qgrep` три подкоманды: `serve`, `search`, `local`. Поддерживаемые
флаги во всех трёх:

| Флаг       | Значение                                                |
|------------|---------------------------------------------------------|
| `-i`       | Игнорировать регистр                                    |
| `-n`       | Префиксовать каждое совпадение глобальным номером строки|
| `-v`       | Инвертировать: выбрать не совпавшие строки              |
| `-E`       | Трактовать паттерн как regexp (по умолчанию — fixed)    |
| `-c`       | Печатать только общее количество совпадений             |

`search` принимает ещё `--workers a,b,c`, `--chunks N`, `--replicas N`.
`local` принимает `--chunks N`.

### Локальный режим

```bash
$ ./bin/qgrep local -n error examples/sample-data/lorem.txt
# (флаги не объединяются в стиле grep: пиши `-i -n`, не `-in`)
1:error: connection refused on startup
5:error: timeout reading upstream
11:error: connection refused on retry
17:error: timeout reading upstream
```

### Распределённый режим

```bash
# В трёх терминалах (или через examples/demo.sh):
./bin/qgrep serve --listen 127.0.0.1:7301
./bin/qgrep serve --listen 127.0.0.1:7302
./bin/qgrep serve --listen 127.0.0.1:7303

# В четвёртом — запускаем координатор:
$ ./bin/qgrep search -i -n --replicas 3 \
    --workers 127.0.0.1:7301,127.0.0.1:7302,127.0.0.1:7303 \
    error examples/sample-data/lorem.txt
1:error: connection refused on startup
5:error: timeout reading upstream
7:ERROR caps: invariant violated
11:error: connection refused on retry
14:ERROR caps: schema mismatch
17:error: timeout reading upstream

```

## Сравнение с системным grep

`./benchmark/compare.sh` замеряет время `grep`, `qgrep local` и
`qgrep search` на одном входе. Подробнее в
[benchmark/README.md](benchmark/README.md).

Примерные цифры на синтетическом файле:

| реализация                        | Лучшее время |
|---------------------------------|--------------|
| `grep -c error file`            | 0.005s |
| `qgrep local -c error file`     | 0.107s |
| `qgrep search -c ... --replicas 3 ... file` | 0.280s |
