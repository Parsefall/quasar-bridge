package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const state = "/data/opt/quasar-bridge"
const bridge = state + "/app/bin/quasar-bridge"
const version = "0.8.2-orion.27"

var console = bufio.NewReader(os.Stdin)
var hostRE = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9.-]{0,180}$")
var modelRE = regexp.MustCompile("^gpt-[a-zA-Z0-9._-]{1,70}$")
var winroot = os.Getenv("SystemRoot")

type target struct {
	address, key, ssh string
	port              int
	batch             bool
}

func ask(label string) string {
	fmt.Print(label + "  ›  ")
	line, e := console.ReadString('\n')
	if e != nil && line == "" {
		os.Exit(0)
	}
	return strings.TrimSpace(line)
}
func yes(label string) bool {
	switch strings.ToLower(ask(label + " [да/нет]")) {
	case "да", "д", "yes", "y":
		return true
	}
	return false
}

type openFilename struct {
	Size               uint32
	Owner, Inst        uintptr
	Filter, Custom     *uint16
	MaxCustom, Index   uint32
	File               *uint16
	MaxFile            uint32
	FileTitle          *uint16
	MaxTitle           uint32
	Initial, Title     *uint16
	Flags              uint32
	Offset, Ext        uint16
	Def                *uint16
	Data, Hook         uintptr
	Template           *uint16
	Reserved           uintptr
	Reserved2, FlagsEx uint32
}

func pick(title string) string {
	var buf [32768]uint16
	label, _ := syscall.UTF16PtrFromString(title)
	d := openFilename{Title: label, File: &buf[0], MaxFile: uint32(len(buf)), Flags: 0x1000 | 0x800 | 0x8 | 0x2000000}
	d.Size = uint32(unsafe.Sizeof(d))
	ok, _, _ := syscall.NewLazyDLL(filepath.Join(winroot, "System32", "comdlg32.dll")).NewProc("GetOpenFileNameW").Call(uintptr(unsafe.Pointer(&d)))
	if ok == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:])
}

const addonChrome = "https://chromewebstore.google.com/detail/get-cookiestxt-locally/cclelndahbckbenkjhflpdbgdldlbecc"
const addonFirefox = "https://addons.mozilla.org/en-US/firefox/addon/get-cookies-txt-locally/"

func openPage(location string) error {
	u, e := url.Parse(location)
	if e != nil || u.User != nil || u.Scheme != "https" || (u.Host != "auth.openai.com" && u.Host != "www.youtube.com" && location != addonChrome && location != addonFirefox) {
		return errors.New("неизвестный адрес")
	}
	return exec.Command(filepath.Join(winroot, "System32", "rundll32.exe"), "url.dll,FileProtocolHandler", location).Start()
}
func (s target) command(ctx context.Context, task string) *exec.Cmd {
	args := []string{"-T", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=20", "-o", "ServerAliveCountMax=3", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-p", strconv.Itoa(s.port)}
	if s.batch {
		args = append(args, "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes")
	} else {
		args = append(args, "-o", "StrictHostKeyChecking=ask")
	}
	if s.key != "" {
		args = append(args, "-o", "IdentitiesOnly=yes", "-i", s.key)
	}
	args = append(args, "root@"+s.address, task)
	c := exec.CommandContext(ctx, s.ssh, args...)
	c.Stderr = os.Stderr
	return c
}
func (s target) run(task string, r io.Reader, limit time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	c := s.command(ctx, task)
	c.Stdin = r
	data, err := c.Output()
	if err != nil {
		return "", errors.New("операция SSH не завершена. Проверь адрес, ключ, права и состояние Станции")
	}
	return strings.TrimSpace(string(data)), nil
}

const preflight = `set -eu
test "$(id -u)" = 0
test "$(uname -m)" = aarch64
case "$(tr -d '\000' </proc/device-tree/model)" in "Yandex Orion"|"Yandex Orion "*) ;; *) echo unsupported; exit 0;; esac
for f in jq sha256sum tar gzip mktemp wget; do command -v "$f" >/dev/null || { echo tools; exit 0; };done
test -r /system/vendor/quasar/quasar.cfg
test -d /etc/init.d
if test -x /data/opt/quasar-bridge/app/bin/quasar-bridge; then
 /data/opt/quasar-bridge/app/bin/quasar-bridge -v; exit 0
fi
for p in /data/opt/quasar-bridge /data/orion-audio-v1 /etc/init.d/S96quasar-bridge /data/quazar/yam/data/plugins/quasar-bridge;do
 if test -e "$p" || test -L "$p";then echo conflict;exit 0;fi
done
if test "$(df -k /data | awk 'END{print $4}')" -lt 460800;then echo space; exit 0;fi
echo ready`

func (s target) install() error {
	code, e := s.run(preflight, nil, 35*time.Second)
	if e != nil {
		return e
	}
	switch code {
	case "ready":
	case "space":
		return errors.New("нужно минимум 450 МиБ свободного места в /data")
	case "unsupported":
		return errors.New("поддерживается только Станция 3 Orion ARM64")
	case "tools":
		return errors.New("в системе не хватает утилит для установки")
	case version:
		fmt.Println("Эта сборка уже установлена. Выбери подключение YouTube.")
		return nil
	default:
		return errors.New("обнаружена другая установка или неизвестная конфигурация. Файлы оставлены на месте")
	}
	if !yes("Установить Bridge и плеер на " + s.address + " с автозапуском? Команды Алисы пока не изменятся.") {
		return nil
	}
	fmt.Println("Загружаю и сверяю пакеты Debian и PyPI…")
	file, e := os.CreateTemp("", "orion-*.tar.gz")
	if e != nil {
		return e
	}
	defer os.Remove(file.Name())
	defer file.Close()
	hash := sha256.New()
	if e = assemble(io.MultiWriter(file, hash), fetchPart); e != nil {
		return e
	}
	if _, e = file.Seek(0, 0); e != nil {
		return e
	}
	fmt.Println("Передаю проверенную сборку. Не отключай питание.")
	task := `set -eu
umask 077
dir=$(mktemp -d /data/orion-inst.XXXXXX)
case "$dir" in /data/orion-inst.??????) ;; *) exit 1 ;; esac
trap 'rm -rf "$dir"' EXIT
cd "$dir"
cat > payload.gz
test "$(sha256sum payload.gz|cut -d " " -f1)" = ` + fmt.Sprintf("%x", hash.Sum(nil)) + `
gzip -dc payload.gz | tar -xf -
sh ./install-orion.sh`
	status, e := s.run(task, file, 6*time.Minute)
	if e != nil || !strings.HasSuffix(status, "installed") {
		return errors.New("установка прервана. Сохрани окно с сообщением и проверь состояние перед повтором")
	}
	fmt.Println("Станция готова к входу. Подключи YouTube и затем включи голосовой профиль.")
	return nil
}

func youtubeOnly(data []byte) bool {
	if len(data) == 0 || len(data) > 65536 {
		return false
	}
	rows := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if !strings.HasPrefix(rows[0], "# Netscape HTTP Cookie File") && !strings.HasPrefix(rows[0], "# HTTP Cookie File") {
		return false
	}
	n := 0
	for _, row := range rows {
		if row == "" || strings.HasPrefix(row, "#") && !strings.HasPrefix(row, "#HttpOnly_") {
			continue
		}
		f := strings.Split(strings.TrimPrefix(row, "#HttpOnly_"), "\t")
		if len(f) != 7 || strings.ContainsAny(row, "\x00\r") {
			return false
		}
		switch strings.TrimPrefix(strings.ToLower(f[0]), ".") {
		case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
			n++
		default:
			return false
		}
	}
	return n > 0
}

var results = map[string]string{
	"empty":   "Сессия на колонке отсутствует.",
	"paired":  "Сессия сохранена на колонке. Доступ можно проверить пунктом 4.",
	"ok":      "Станция сама получила и декодировала звук. ПК для воспроизведения можно выключить.",
	"invalid": "Файл не принят. Нужен cookies.txt только для YouTube.",
	"login":   "YouTube не подтвердил доступ. Проверь вход и выбранный файл. Привязка не изменена.",
	"decoder": "Звук тестового ролика подтвердить не удалось. Привязка не изменена.",
	"source":  "Аудиопоток недоступен. Проверь сеть и доступность видео. Привязка не изменена.",
	"storage": "Не удалось записать изменения на Станции.",
}

func (s target) youtube(op string) error {
	var f []byte
	if op == "pair" {
		fmt.Print("\n  YouTube   /   привязка плеера\n\n")
		fmt.Println("  1   Открыть YouTube в браузере\n  2   Сначала открыть страницу Get cookies.txt LOCALLY для Chrome или Edge\n  3   Сначала открыть страницу Get cookies.txt LOCALLY для Firefox\n  4   Выбрать готовый файл\n  0   Назад")
		action := ask("Как продолжить?")
		if action != "1" && action != "2" && action != "3" && action != "4" {
			return nil
		}
		if action != "4" {
			if action == "2" || action == "3" {
				extension := addonChrome
				if action == "3" {
					extension = addonFirefox
				}
				fmt.Println("Расширение стороннее. Проверь автора и доступ к данным браузера. Используй отдельный профиль.\n" + extension)
				if e := openPage(extension); e != nil {
					return e
				}
				if !yes("Продолжить и открыть YouTube?") {
					return nil
				}
			}
			fmt.Print("\n  • Войди в свой аккаунт на сайте YouTube. Для отдельной сессии используй отдельный профиль.\n  • На вкладке youtube.com выбери в расширении экспорт текущего сайта в формате Netscape.\n  • Сохрани cookies.txt и закрой эту вкладку. Не экспортируй все сайты.\n  • Не отправляй файл в чат. Кто получил файл, может пользоваться аккаунтом.\n")
			if e := openPage("https://www.youtube.com/"); e != nil {
				return e
			}
			ask("После экспорта нажми Enter для выбора файла")
		}
		name := pick("Выбери cookies.txt только для YouTube")
		if name == "" {
			return nil
		}
		info, e := os.Lstat(name)
		if e != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
			return errors.New("нужен обычный файл до 64 КиБ")
		}
		f, e = os.ReadFile(name)
		defer clear(f)
		if e != nil || !youtubeOnly(f) {
			return errors.New("файл не подходит или содержит другие сайты. Ничего не передано")
		}
		if !yes("Передать сессию на " + s.address + ", проверить тестовый ролик и сохранить при успехе? Возможна запись в историю YouTube.") {
			return nil
		}
		op = "pair " + strconv.Itoa(len(f))
	}
	if op == "remove" && !yes("Удалить только сессию плеера с этой Станции?") {
		return nil
	}
	fmt.Println("Связываюсь со Станцией…")
	input := io.MultiReader(strings.NewReader(op+"\n"), bytes.NewReader(f), strings.NewReader("quit\n"))
	out, e := s.run("SSL_CERT_FILE=/system/vendor/quasar/ca-certificates.crt "+bridge+" -youtube-setup", input, 70*time.Second)
	if e != nil {
		return e
	}
	result, ok := strings.CutPrefix(out, "orion-youtube-1\n")
	if !ok || results[result] == "" {
		return errors.New("нужна совместимая сборка Orion")
	}
	fmt.Println(results[result])
	if len(f) > 0 {
		fmt.Println("Удали временный файл с ПК после подключения. Не передавай его другим.")
	}
	return nil
}

func (s target) activate() error {
	if !yes("Для новой установки войти в ChatGPT владельца и подключить голосовые команды? Текст вопросов получит его ChatGPT.") {
		return nil
	}
	ln, e := net.Listen("tcp4", "127.0.0.1:1455")
	if e != nil {
		return errors.New("локальный порт 1455 занят. Закрой другие окна авторизации")
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	defer cancel()
	c := s.command(ctx, "SSL_CERT_FILE=/system/vendor/quasar/ca-certificates.crt "+bridge+" -orion-setup-login")
	input, e := c.StdinPipe()
	if e != nil {
		return e
	}
	out, e := c.StdoutPipe()
	if e != nil {
		return e
	}
	if e = c.Start(); e != nil {
		return e
	}
	defer func() { input.Close(); cancel(); c.Wait() }()
	scan := bufio.NewScanner(out)
	if !scan.Scan() {
		return errors.New("доступно при новой установке Orion")
	}
	result := scan.Text()
	if strings.HasPrefix(result, "https://auth.openai.com/") {
		u, err := url.Parse(result)
		if err != nil || u.Query().Get("state") == "" || u.Query().Get("redirect_uri") != "http://127.0.0.1:1455/auth/callback" {
			return errors.New("неверный адрес входа")
		}
		done := make(chan string, 1)
		srv := http.Server{ReadHeaderTimeout: 4 * time.Second, MaxHeaderBytes: 32768, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			if r.Host != "127.0.0.1:1455" || r.URL.Path != "/auth/callback" || r.Method != "GET" || r.URL.Query().Get("state") != u.Query().Get("state") {
				http.NotFound(w, r)
				return
			}
			select {
			case done <- "http://127.0.0.1:1455" + r.URL.RequestURI():
			default:
			}
			fmt.Fprint(w, "Ответ получен. Вернись в окно Orion и дождись проверки на колонке.")
		})}
		go srv.Serve(ln)
		defer srv.Close()
		if err = openPage(result); err != nil {
			return err
		}
		fmt.Println("Заверши вход у OpenAI в браузере.")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case callback := <-done:
			if _, err = fmt.Fprintln(input, callback); err != nil {
				return err
			}
		}
		if !scan.Scan() {
			return errors.New("ответ не подтверждён")
		}
		result = scan.Text()
	}
	model, ok := strings.CutPrefix(result, "model ")
	if !ok || !modelRE.MatchString(model) {
		return errors.New("нет доступной модели или установка уже активирована")
	}
	if !yes("Модель " + model + ". Проверить связь и переключить Алису на GPT с резервной копией?") {
		return nil
	}
	status, e := s.run("sh "+state+"/orion-fresh/activate.sh "+model, nil, 130*time.Second)
	if e != nil || !strings.HasSuffix(status, "activated") {
		return errors.New("не удалось подтвердить активацию. Проверь доступ к ChatGPT и состояние Bridge")
	}
	fmt.Println("Голосовой профиль подключён. Для применения перезапусти колонку.")
	return nil
}

func (s target) menu() {
	fmt.Println("\n  ORION    /    Станция 3    /    " + s.address + "    /    " + version)
	for {
		fmt.Println("\n  1   Проверить и установить на новую Станцию\n  2   Подключить YouTube к плееру колонки\n  3   Проверить привязку YouTube\n  4   Проверить звук без динамика\n  5   Подключить ChatGPT и голосовой профиль новой установки\n  6   Отвязать YouTube\n  7   Вернуть штатный маршрут Алисы\n  0   Выйти")
		var err error
		switch ask("Выбери пункт") {
		case "0":
			return
		case "1":
			err = s.install()
		case "2":
			err = s.youtube("pair")
		case "3":
			err = s.youtube("status")
		case "4":
			if yes("Проверить несколько секунд ролика Blender? Может отразиться в истории.") {
				err = s.youtube("test")
			}
		case "5":
			err = s.activate()
		case "6":
			err = s.youtube("remove")
		case "7":
			if yes("Вернуть штатный маршрут Алисы из резервной копии новой установки?") {
				_, err = s.run("cd "+state+" && test -f orion-fresh/profile.sh && sh app/control.sh rollback", nil, time.Minute)
				if err == nil {
					fmt.Println("Маршрут восстановлен. Перезапусти Станцию. Учётные записи сохранены.")
				}
			}
		}
		if err != nil {
			fmt.Println("  •", err)
		}
	}
}
func main() {
	kernel := syscall.NewLazyDLL(filepath.Join(winroot, "System32", "kernel32.dll"))
	kernel.NewProc("SetConsoleOutputCP").Call(65001)
	kernel.NewProc("SetConsoleCP").Call(65001)
	s := target{}
	flag.StringVar(&s.address, "host", "", "адрес колонки")
	flag.IntVar(&s.port, "port", 2222, "SSH-порт")
	flag.StringVar(&s.key, "key", "", "путь к ключу SSH")
	flag.BoolVar(&s.batch, "agent", false, "использовать разблокированный Git SSH agent")
	check := flag.Bool("check", false, "только проверка совместимости и статуса без изменений")
	flag.Parse()
	s.ssh = filepath.Join(winroot, "System32", "OpenSSH", "ssh.exe")
	if s.batch {
		s.ssh = filepath.Join(os.Getenv("ProgramFiles"), "Git", "usr", "bin", "ssh.exe")
	}
	if _, err := os.Stat(s.ssh); err != nil {
		ask("Не найден клиент OpenSSH. Включи его в дополнительных компонентах Windows. Enter для выхода")
		return
	}
	if s.address == "" {
		fmt.Println("ORION    /    Установка на Яндекс Станцию 3\n\nНужен готовый SSH-доступ владельца. Сверь отпечаток ключа хоста при первом подключении.")
		s.address = ask("IP колонки или имя из SSH config")
		if p := ask("Порт SSH  [Enter = 2222]"); p != "" {
			s.port, _ = strconv.Atoi(p)
		}
		if yes("Выбрать файл SSH-ключа владельца? Для стандартного ключа или агента выбери нет.") {
			s.key = pick("Ключ владельца для OpenSSH")
			if s.key == "" {
				return
			}
		}
	}
	if !hostRE.MatchString(s.address) || s.port < 1 || s.port > 65535 {
		fmt.Println("Проверь адрес и порт")
		return
	}
	if *check {
		v, e := s.run(preflight, nil, 25*time.Second)
		if e != nil {
			fmt.Println(e)
			os.Exit(1)
		}
		if v != version && v != "ready" {
			fmt.Println("unavailable")
			os.Exit(2)
		}
		fmt.Println(v)
		if v == version {
			if e = s.youtube("status"); e != nil {
				fmt.Println(e)
				os.Exit(1)
			}
		}
		return
	}
	s.menu()
}
