CC := gcc
CFLAGS := -std=c11 -Wall -Wextra -Iinclude

all: app

app: src/model.c src/utils.c src/engine.c src/bonus.c src/main.c
	$(CC) $(CFLAGS) -o app src/model.c src/utils.c src/engine.c src/bonus.c src/main.c

clean:
	rm -f app
