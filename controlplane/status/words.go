package status

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// words are the texts of the page in one language.
type words struct {
	Code, Services, History, Incidents, NoIncident, Today, Ongoing, Footer string

	states                                                map[state]string
	allWork, noOutage, nothingKnown, oneDown, severalDown string
	since, othersWork, otherWorks, updated                string
	noData, noInterruption, interruption                  string
	from, still                                           string
	lessThanAMinute, minutes, hours                       string
	months                                                [12]string
	decimal                                               string
}

var english = words{
	Code: "en", Services: "Service status", History: "The last 30 days", Incidents: "Incidents", NoIncident: "None in the last 30 days.",
	Today: "Today", Ongoing: "ongoing", Footer: "Times: %s. Provided by Soaig.",
	states:  map[state]string{operational: "Operational", down: "Down", stopped: "Stopped", unknown: "Unknown"},
	allWork: "All services work.", noOutage: "No known outage.", nothingKnown: "The state of the services is unknown.",
	oneDown: "The service %s is down.", severalDown: "%d services are down.",
	since: "For %s.", othersWork: "The %d other services work.", otherWorks: "The other service works.", updated: "Updated at %s.",
	noData: "no data", noInterruption: "no interruption", interruption: "%s of interruption",
	from: "%s, from %s to %s, %s", still: "%s, since %s",
	lessThanAMinute: "less than a minute", minutes: "%d min", hours: "%d h %02d min",
	months:  [12]string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"},
	decimal: ".",
}

var french = words{
	Code: "fr", Services: "État des services", History: "Les 30 derniers jours", Incidents: "Incidents", NoIncident: "Aucun au cours des 30 derniers jours.",
	Today: "Aujourd'hui", Ongoing: "en cours", Footer: "Heures : %s. Fourni par Soaig.",
	states:  map[state]string{operational: "Opérationnel", down: "En panne", stopped: "Arrêté", unknown: "Inconnu"},
	allWork: "Tous les services fonctionnent.", noOutage: "Aucune panne connue.", nothingKnown: "L'état des services est inconnu.",
	oneDown: "Le service %s est en panne.", severalDown: "%d services sont en panne.",
	since: "Depuis %s.", othersWork: "Les %d autres services fonctionnent.", otherWorks: "L'autre service fonctionne.", updated: "Mis à jour à %s.",
	noData: "pas de donnée", noInterruption: "aucune interruption", interruption: "%s d'interruption",
	from: "%s, de %s à %s, %s", still: "%s, depuis %s",
	lessThanAMinute: "moins d'une minute", minutes: "%d min", hours: "%d h %02d min",
	months:  [12]string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"},
	decimal: ",",
}

// wordsFor follows the first language of the browser.
func wordsFor(accepted string) *words {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(accepted)), "fr") {
		return &french
	}
	return &english
}

func (w *words) duration(d time.Duration) string {
	minutes := int(d.Minutes())
	switch {
	case minutes < 1:
		return w.lessThanAMinute
	case minutes < 60:
		return fmt.Sprintf(w.minutes, minutes)
	default:
		return fmt.Sprintf(w.hours, minutes/60, minutes%60)
	}
}

func (w *words) date(at time.Time) string {
	return fmt.Sprintf("%d %s", at.Day(), w.months[at.Month()-1])
}

// percent rounds down: 100% means that there was no outage.
func (w *words) percent(share float64) string {
	text := fmt.Sprintf("%.2f", math.Floor(share*10000)/100)
	return strings.Replace(strings.TrimSuffix(text, ".00"), ".", w.decimal, 1) + " %"
}

func clock(at time.Time) string { return at.Format("15:04") }
