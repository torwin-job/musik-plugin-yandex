PLUGINS_DIR ?= $(HOME)/.local/share/musik/plugins
BIN ?= yandex-plugin
FORCE ?= 0

.PHONY: build describe install clean

build:
	go build -o $(BIN) ./cmd/yandex-plugin

describe: build
	./$(BIN) describe

install: build
	mkdir -p "$(PLUGINS_DIR)"
	cp "$(BIN)" "$(PLUGINS_DIR)/$(BIN)"
	@abs="$(PLUGINS_DIR)/$(BIN)"; \
	manifest="$(PLUGINS_DIR)/yandex.json"; \
	if [ -f "$$manifest" ] && [ "$(FORCE)" != "1" ]; then \
		echo "keep existing $$manifest (FORCE=1 to overwrite)"; \
	else \
		printf '%s\n' \
			'{' \
			'  "id": "yandex",' \
			'  "name": "Яндекс Музыка",' \
			'  "version": "1.0.0",' \
			'  "description": "Поиск и импорт музыки из Яндекса",' \
			'  "protocol": "1",' \
			'  "capabilities": ["library.search", "library.import_url"],' \
			'  "executable": "'"$$abs"'"' \
			'}' > "$$manifest"; \
		echo "wrote $$manifest"; \
	fi
	@echo "put OAuth token in $(PLUGINS_DIR)/token (mode 0600)"
	@echo "restart the player so it reloads plugins"

clean:
	rm -f $(BIN)
