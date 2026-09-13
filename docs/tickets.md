# Bordausweise

Für jede bestätigte Buchung liegt eine Datei in `TICKETS_DIR`, Vorgabe
`./tickets`. Es gibt eine Datei je Buchung, benannt nach ihrer ID: die Buchung
`bk-000042` liegt unter `bk-000042.pdf`.

## Schreiben und Lesen

Geschrieben wird die Datei allein vom Worker, gestartet mit `ferry worker`,
und zwar bevor er die Buchung auf `confirmed` setzt. Scheitert das Schreiben,
etwa weil das Verzeichnis nicht beschreibbar ist, bleibt die Buchung auf
`pending` stehen. Der Anspruch geht zurück in die Warteschlange. Der nächste
Takt greift die Buchung erneut auf und rechnet sie ein zweites Mal ab.

Der Worker legt `TICKETS_DIR` beim Start selbst an, falls es noch nicht
existiert. Gelingt ihm das nicht, startet er nicht. In einem Image, das nicht
als root läuft, muss der Pfad deshalb auf ein beschreibbares Mount zeigen.
Seinen Ticket-Ordner nennt der Worker in seiner Startzeile im Log.

Gelesen wird die Datei allein von `ferry serve`, über den Endpunkt
`GET /bookings/{id}/ticket`. Der Server rendert selbst nichts, er liefert nur
aus, was der Worker zuvor geschrieben hat. Er legt das Verzeichnis nicht an
und startet unabhängig davon, ob es existiert oder beschreibbar ist.

## Wenn beide Prozesse nicht dasselbe Verzeichnis sehen

Weil der eine Prozess schreibt und der andere liest, müssen beide auf
dasselbe Verzeichnis zeigen. Tun sie es nicht, entsteht eine Buchung, die in
der Datenbank als `confirmed` steht, deren Bordausweis die API aber nicht
findet. Der Endpunkt antwortet in diesem Fall mit `500`. In einem Deployment
mit Containern ist das der typische Befund für ein Volume, das nur in einen
der beiden Container gemountet ist.

## Das Format

Ein Bordausweis ist ein einseitiges PDF in der Schrift Courier, erzeugt aus
der Vorlage `assets/tickets/ticket.txt.tmpl`. Die Vorlage liest der Worker
beim Start aus `ASSETS_DIR`, Vorgabe `./assets`. Ohne das Verzeichnis mit den
Vorlagen startet der Worker nicht.
