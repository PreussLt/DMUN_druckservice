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

	_ = os.MkdirAll(tempDir, os.ModePerm)

	c, err := client.DialTLS(imapServer, nil)
	if err != nil {
		log.Fatal("Verbindung fehlgeschlagen:", err)
	}
	defer c.Logout()

	if err := c.Login(email, password); err != nil {
		log.Fatal("Login fehlgeschlagen:", err)
	}

	mbox, err := c.Select("INBOX", false)
	if err != nil {
		log.Fatal(err)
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
		done <- c.Fetch(seqset, []imap.FetchItem{imap.FetchEnvelope, imap.FetchRFC822}, messages)
	}()

	for msg := range messages {
		subject := msg.Envelope.Subject

		// Prüfung: Muss SEK enthalten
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

			// Skalierungsmodus ermitteln
			scaleMode := "FitToPage" // Standard
			if strings.Contains(subject, "_S_Orig") {
				scaleMode = "OriginalSize"
			}

			fmt.Printf("Verarbeite: %s (Kopien: %d, Farbe: %t, Duplex: %s, Skalierung: %s)\n", subject, anzahl, isColor, duplexMode, scaleMode)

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

						// Drucken auf Standarddrucker
						for i := 1; i <= anzahl; i++ {
							fmt.Printf("Drucke %d/%d: %s (Skalierung gewünscht: %s)\n", i, anzahl, filename, scaleMode)

							// 1. Temporär den Windows-Drucker für Farbe/Duplex konfigurieren
							psScript := fmt.Sprintf(`
$printer = (Get-CimInstance -ClassName Win32_Printer -Filter "Default=true").Name
if ($printer) {
    Set-PrintConfiguration -PrinterName $printer -Color %s -DuplexingMode %s
}
`, colorStr, duplexMode)

							setupCmd := exec.Command("powershell", "-Command", psScript)
							setupCmd.Run()

							// 2. Das PDF lautlos über PDFtoPrinter drucken (PDFtoPrinter.exe muss im Verzeichnis liegen oder im Pfad sein)
							// Die Skalierung (FitToPage/Original) wird hier von PDFtoPrinter automatisch (meist Fit) übernommen.
							// Für eine granulare Skalierungskontrolle wäre z.B. SumatraPDF besser (mit Parameter -print-settings "noscale")
							printCmd := exec.Command("PDFtoPrinter.exe", filePath)
							err := printCmd.Run()
							if err != nil {
								fmt.Println("Fehler beim Drucken (Ist PDFtoPrinter.exe installiert/im Pfad?):", err)
							}

							time.Sleep(3 * time.Second)
						}
						os.Remove(filePath)
					}
				}
			}
		}
	}
}
