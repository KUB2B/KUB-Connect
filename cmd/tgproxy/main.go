// Command tgproxy checks whether Telegram's web endpoints are reachable from
// this network and runs the local Telegram proxy without the GUI. A debugging
// tool, not part of releases.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync"
	"time"

	"github.com/zki/vless-client/internal/tgproxy"
)

func main() {
	port := flag.Int("port", 1443, "локальный порт")
	flag.Parse()

	fmt.Println("Проверка пути к Telegram. VPN на компьютере и роутере должен быть выключен.")
	fmt.Println()
	type result struct {
		d   time.Duration
		err error
	}
	var res [5][2]result
	var wg sync.WaitGroup
	for dc := range res {
		for m := range res[dc] {
			wg.Go(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				d, err := tgproxy.Probe(ctx, nil, dc+1, m == 1)
				res[dc][m] = result{d, err}
			})
		}
	}
	wg.Wait()
	ok := 0
	for dc := range res {
		for m, kind := range []string{"сообщения", "файлы    "} {
			if r := res[dc][m]; r.err != nil {
				fmt.Printf("  Дата-центр %d, %s  ОШИБКА: %v\n", dc+1, kind, r.err)
			} else {
				ok++
				fmt.Printf("  Дата-центр %d, %s  работает, %d мс\n", dc+1, kind, r.d.Milliseconds())
			}
		}
	}
	fmt.Printf("\nОтветили %d из 10.\n\n", ok)

	secret := tgproxy.NewSecret()
	cfg := tgproxy.Config{Port: *port, Secret: secret, Logf: log.Printf}
	var once sync.Once
	cfg.OnChange = func() { once.Do(func() { log.Print("Telegram подключился к прокси") }) }
	p, err := tgproxy.Start(cfg)
	if err != nil {
		fmt.Printf("Порт %d недоступен (%v), беру свободный.\n", *port, err)
		cfg.Port = 0
		if p, err = tgproxy.Start(cfg); err != nil {
			fmt.Println("Не удалось запустить прокси:", err)
			fmt.Println("Нажмите Enter, чтобы выйти.")
			fmt.Scanln()
			os.Exit(1)
		}
	}
	fmt.Println("Прокси запущен. Откройте ссылку (Win+R или «Избранное» в Telegram) и нажмите «Подключить»:")
	fmt.Println()
	fmt.Println("  " + tgproxy.Link(p.Port(), secret))
	fmt.Println()
	fmt.Println("Не закрывайте окно, пока проверяете. Выход: Ctrl+C.")
	fmt.Println("После проверки выключите прокси в настройках Telegram.")

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	<-stop
	p.Stop()
}
