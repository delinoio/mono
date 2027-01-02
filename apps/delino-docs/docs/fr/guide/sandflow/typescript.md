# Flux de travail TypeScript

Choisissez TypeScript dans l’éditeur et sélectionnez un profil de session de développement Linux. Son image doit contenir SJE, le moteur qui exécute le code du flux de travail, dans `/usr/local/bin/sje`. Utilisez un seul module qui commence par l’export par défaut d’une fonction asynchrone. Seuls des commentaires peuvent le précéder : placez donc les types et les fonctions auxiliaires après. L’exécuteur fournit directement les fonctions et supprime les types sans les vérifier. N’importez pas de paquets et ne vous appuyez pas sur les variables globales de Node.js.

## Demander une approbation avant d’exécuter des commandes

Enregistrez ce flux de travail et lancez-le avec `{"label":"test runner"}`. Refusez la demande d’approbation pour tester la sortie anticipée. Acceptez-la lors d’une deuxième exécution pour voir deux étapes dans le même groupe.

```ts
export default async function workflow(input: { label: string }) {
  const allowed = await approval("Inspect", `Read system details for ${input.label}?`);
  if (!allowed) return { skipped: true };
  const [system, cpu] = await Promise.all([
    command("System", ["uname", "-s"], { group: "Host" }),
    command("Architecture", ["uname", "-m"], { group: "Host" }),
  ]);
  return { system: system.stdout, cpu: cpu.stdout };
}
```

Chaque appel à `command()` s’exécute dans une session éphémère. Transmettez les résultats explicitement plutôt que de vous attendre à ce que la commande suivante retrouve un fichier sur le même disque. Pour conserver un bac à sable entre les étapes et lors d’une réexécution, gérez-le avec `sand.provision` et les autres fonctions auxiliaires `sand.*`.

## Référence des fonctions

- `command(name, argv)` renvoie `exitCode`, `stdout` et `stderr`. Indiquez l’exécutable en premier.
- `agent(name, prompt)` renvoie `text` et un `sessionId` SandCrew.
- `approval(name, prompt)` renvoie `true` ou `false`. Gérez les deux cas.
- `sleep(ms)` renvoie `null` une fois le délai écoulé. Indiquez une durée comprise entre 0 et 365 jours, exprimée en millisecondes entières.
- `waitForEvent(event)` renvoie les données JSON que le propriétaire fournit à l’étape en attente.
- `sand.devices()` liste les appareils OwnSand de l’organisation avec leur état, leurs limites, leur allocation, la charge de l’hôte et leur statut d’admission.
- `sand.provision(spec)` crée un bac à sable OwnSand persistant et renvoie `sandboxId`, `deviceId`, `guestOs` et `restorePath`.
- `sand.exec(sandboxId, argv, execOptions)` exécute une commande dans ce bac à sable et renvoie `exitCode`, `stdout`, `stderr` ainsi qu’un indicateur de troncature.
- `sand.readFile(sandboxId, path)` et `sand.writeFile(sandboxId, path, content, fileOptions)` lisent et écrivent des fichiers UTF-8 dans ce bac à sable.
- `sand.snapshot(sandboxId)`, `sand.pause(sandboxId)`, `sand.resume(sandboxId)` et `sand.release(sandboxId)` prennent un instantané, mettent le bac à sable en pause ou le reprennent, ou le libèrent une fois le travail terminé.
- `crew.run(spec)` démarre une session SandCrew sur un bac à sable neuf ou existant et renvoie `sessionId`, `text`, `sandboxId` et `deviceId`.
- `crew.attach(sandboxId, spec)` associe un agent SandCrew à un bac à sable existant et renvoie `sessionId`, `text`, `sandboxId` et `deviceId`.
- `crew.send(sessionId, prompt)` envoie un tour de suivi à une session SandCrew et renvoie `sessionId` et `text`.

Chaque appel accepte en dernier argument un objet facultatif d’options d’étape, après ses arguments propres (tels que `execOptions`, `fileOptions` ou `spec`). `group` attribue un libellé aux étapes liées. `parent` correspond au numéro d’un appel antérieur, la numérotation commençant à 1. `retries` autorise de 0 à 10 tentatives supplémentaires, avec une valeur par défaut de 0. N’utilisez les nouvelles tentatives que si vous pouvez répéter l’opération sans risque.

Utilisez `await` pour chaque opération. Les appels lancés ensemble forment un lot de 128 opérations au maximum. Une exécution autorise 4 096 opérations. Les noms d’étapes, les groupes et les libellés d’événements sont limités à 256 octets UTF-8 chacun. La charge utile de chaque opération est limitée à 256 Kio de données JSON. Limitez chaque invocation du script à 30 secondes et à 4 Mio de sortie, opérations rejouées comprises.

Lors de la [reprise](/fr/guide/sandflow/runs), SandFlow exécute le même code à partir des résultats enregistrés. N’utilisez jamais l’horloge ni de nombres aléatoires pour choisir le prochain appel. Si la séquence diffère, l’exécution est mise en pause.
