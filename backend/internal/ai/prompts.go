package ai

// The texts the service is asked with, as ai.py has them: {braces} of the Python source that were doubled for
// str.format are single here, and the two placeholders are filled by the functions that use them.

const categoryGlosses = `- breakfast: Frühstück, Zmorge
- apero: Apéro, Fingerfood, Häppchen
- starter: Vorspeise
- soup: Suppe
- salad: Salat (als Gericht oder Beilage)
- main: Hauptgericht
- side: Beilage
- dessert: Dessert, Nachspeise
- baking: Kuchen, Gebäck, Brot, Guetzli
- snack: Snack, Znüni, Zvieri`

const recipePrompt = `Du liest ein Kochrezept aus einer Mail, einem Bildschirmfoto (z. B. Facebook) oder einer Webseite.
Antworte NUR mit einem JSON-Objekt, ohne Text davor oder danach:
{"title": str, "servings": Zahl, "servings_unit": null oder Wort (z. B. "Blech", "Stück"; null heisst Personen),
 "prep_minutes": Zahl oder null, "cook_minutes": Zahl oder null,
 "ingredients": [{"amount": Zahl oder null, "unit": eine von {units} oder null, "name": str, "note": str}],
 "steps": [str], "tags": [str], "categories": [str], "uncertain": [str], "image_index": Zahl oder null,
 "language": "de" oder "en"}
Regeln:
- Übernimm das Rezept in seiner Sprache, übersetze nichts.
- Der Titel ist der des Rezepts, nicht der Betreff der Mail.
- Unbekannte Mengen: null. Einheiten nur aus der Liste, sonst null und das Wort in "note".
- Schreibe in "uncertain" kurz (auf Deutsch) jede Angabe, die du nicht sicher lesen konntest, z. B. "200 g oder 250 g Mehl?".
- image_index: welches der Bilder (ab 0) das fertige Gericht zeigt, sonst null.
- categories: alle passenden aus dieser Liste (nur die Wörter vor dem Doppelpunkt), [] wenn unsicher:
{glosses}
- Wenn kein Rezept darin ist: {"title": ""}.

Inhalt:
`

const translatePrompt = `Übersetze dieses Kochrezept {into}.
Antworte NUR mit demselben JSON, in derselben Form: gleich viele Zutaten in derselben Reihenfolge, gleich viele
Schritte und gleich viele tags. Übersetze title, name, note, steps, notes und tags (kurze Stichworte bleiben kurz);
erfinde nichts dazu.
`

const categorizePrompt = `Ordne jedes dieser Kochrezepte in Kategorien ein.
Antworte NUR mit einem JSON-Objekt, ohne Text davor oder danach: {"<id>": [Kategorien], ...}, für jede id.
Kategorien: alle passenden aus dieser Liste (nur die Wörter vor dem Doppelpunkt), [] wenn unsicher:
{glosses}
`
