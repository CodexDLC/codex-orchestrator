# Changelog

## v0.2.0

- Added `coder_expert` for work that requires independent planning and component design. Installation and sync register it when the model cache lists `gpt-6.3-astra` with `medium`.
- Split the instructions for plan execution, local technical choices and independent implementation. All three roles retain the existing review process and file ownership rules.
- Fresh profiles now prefer XHigh for the primary coder and Sol 6.1 High for review. Existing assignments are preserved.

**Upgrade from v0.1.0** — Extract the [release archive](https://github.com/CodexDLC/codex-orchestrator/releases/tag/v0.2.0) outside the installed directory. Run the new binary with `sync --yes`, then `doctor` and `models`. Start a new Codex session. If a manually created `coder_expert.toml` blocks registration, review it before allowing replacement. If Astra Medium is unavailable, refresh the model cache in Codex and repeat sync when the model is listed.

## Изменения в v0.2.0

- Появился `coder_expert` для задач, где исполнителю нужно самому составить план и спроектировать компоненты. Установка и синхронизация регистрируют его при наличии `gpt-6.3-astra` с `medium` в списке доступных моделей.
- У трёх кодеров теперь разные инструкции в зависимости от самостоятельности. Правила ревью и границы редактирования файлов сохраняются.
- В новом профиле основной кодер получает предпочтительный уровень XHigh, а ревизор — Sol 6.1 High. Ранее настроенные назначения сохраняются.

**Обновление с v0.1.0** — Распакуйте [архив выпуска](https://github.com/CodexDLC/codex-orchestrator/releases/tag/v0.2.0) вне установленной папки. Запустите новый бинарник с `sync --yes`, затем выполните `doctor` и `models`. Откройте новую сессию Codex. Если регистрации мешает созданный вручную `coder_expert.toml`, проверьте его перед разрешением на замену. Если Astra Medium недоступна, обновите кэш моделей в Codex и повторите синхронизацию после появления модели.
