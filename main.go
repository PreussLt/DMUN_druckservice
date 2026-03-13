package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-message/mail"
	"github.com/joho/godotenv"
)

func getEnv(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}

func main() {
	// .env Datei laden
	if err := godotenv.Load(); err != nil {
		log.Println("Hinweis: Keine .env Datei gefunden, verwende Umgebungsvariablen oder Fallbacks")
	}

	imapServer := getEnv("IMAP_SERVER", "imap.gmail.com:993")
	email := getEnv("EMAIL", "druckservice@muns-sh.de")
	password := getEnv("PASSWORD", "xxxx xxxx xxxx xxxx")
	tempDir := getEnv("TEMP_DIR", "C:\\Temp\\DruckService")

	// Überprüfung: PDFtoPrinter.exe vorhanden?
	if _, err := exec.LookPath("./PDFtoPrinter.exe"); err != nil {
		fmt.Println("!!! FEHLER: PDFtoPrinter.exe wurde nicht gefunden !!!")
		fmt.Println("Bitte lege die Datei 'PDFtoPrinter.exe' direkt in diesen lokalen Ordner.")
		fmt.Println("Download unter: http://www.columbia.edu/~em36/pdftoprinter.html")
		os.Exit(1)
	}

	fmt.Println("-------------------------------------------")
	fmt.Println("   DMUN Druckservice Hintergrunddienst")
	fmt.Println("-------------------------------------------")
	fmt.Printf("Postfach: %s\n", email)
	fmt.Printf("Temp-Ordner: %s\n", tempDir)
	fmt.Println("Intervall: 30 Sekunden")
	fmt.Println("Dienst aktiv. Drücke Strg+C zum Beenden.")
	fmt.Println("-------------------------------------------")

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	// Sofortiger erster Check
	checkAndPrint(imapServer, email, password, tempDir)

	for range ticker.C {
		checkAndPrint(imapServer, email, password, tempDir)
	}
}

func checkAndPrint(imapServer, email, password, tempDir string) {
	log.Printf("[%s] Suche nach neuen Druckaufträgen...", time.Now().Format("15:04:05"))

	_ = os.MkdirAll(tempDir, os.ModePerm)

	c, err := client.DialTLS(imapServer, nil)
	if err != nil {
		log.Println("Verbindung fehlgeschlagen:", err)
		return
	}
	defer c.Logout()

	if err := c.Login(email, password); err != nil {
		log.Println("Login fehlgeschlagen:", err)
		return
	}

	mbox, err := c.Select("INBOX", false)
	if err != nil {
		log.Println("Postfach konnte nicht ausgewählt werden:", err)
		return
	}

	if mbox.Messages == 0 {
		return
	}

	criteria := imap.NewSearchCriteria()
	criteria.WithoutFlags = []string{imap.SeenFlag}
	uids, _ := c.Search(criteria)

	if len(uids) == 0 {
		return
	}

	seqset := new(imap.SeqSet)
	seqset.AddNum(uids...)

	messages := make(chan *imap.Message, 10)
	done := make(chan error, 1)
	go func() {
		done <- c.Fetch(seqset, []imap.FetchItem{imap.FetchEnvelope, imap.FetchRFC822, imap.FetchUid}, messages)
	}()

	for msg := range messages {
		subject := msg.Envelope.Subject

		if strings.Contains(strings.ToUpper(subject), "SEK") {
			// Anzahl ermitteln (_X_)
			anzahl := 1
			reAnzahl := regexp.MustCompile(`_X_(\d+)`)
			if match := reAnzahl.FindStringSubmatch(subject); len(match) > 1 {
				anzahl, _ = strconv.Atoi(match[1])
			}

			// Farbmodus ermitteln
			isColor := false
			colorStr := "$false"
			if strings.Contains(subject, "_C_Color") {
				isColor = true
				colorStr = "$true"
			}

			// Duplex Modus ermitteln
			duplexMode := "OneSided"
			if strings.Contains(subject, "_D_2L") {
				duplexMode = "TwoSidedLongEdge"
			} else if strings.Contains(subject, "_D_2S") {
				duplexMode = "TwoSidedShortEdge"
			}

			fmt.Printf(">>> Auftrag erkannt: %s (Kopien: %d, Farbe: %t, Duplex: %s)\n", subject, anzahl, isColor, duplexMode)

			mr, err := mail.CreateReader(msg.GetBody(&imap.BodySectionName{}))
			if err != nil {
				continue
			}

			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					break
				}

				switch h := p.Header.(type) {
				case *mail.AttachmentHeader:
					filename, _ := h.Filename()
					if filename != "" && strings.HasSuffix(strings.ToLower(filename), ".pdf") {
						filePath := tempDir + "\\" + filename
						file, _ := os.Create(filePath)
						io.Copy(file, p.Body)
						file.Close()

						for i := 1; i <= anzahl; i++ {
							fmt.Printf("    Drucke %d/%d: %s\n", i, anzahl, filename)
							psScript := fmt.Sprintf(`
							$printer = (Get-CimInstance -ClassName Win32_Printer -Filter "Default=true").Name
							if ($printer) {
								Set-PrintConfiguration -PrinterName $printer -Color %s -DuplexingMode %s
							}
							`, colorStr, duplexMode)
							_ = exec.Command("powershell", "-Command", psScript).Run()

							err := exec.Command("./PDFtoPrinter.exe", filePath).Run()
							if err != nil {
								fmt.Println("    [!] Fehler beim Drucken:", err)
							}
							time.Sleep(3 * time.Second)
						}
						os.Remove(filePath)
					}
				}
			}
			// Mail als gelesen markieren
			seq := new(imap.SeqSet)
			seq.AddNum(msg.Uid)
			c.UidStore(seq, imap.AddFlags, []interface{}{imap.SeenFlag}, nil)
		}
	}
}
