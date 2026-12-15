# Alexa

"Alexa, ask my truck to lock." The skill can lock the truck, stop the
engine, and start it with a spoken voice PIN. It can't unlock: that was
left out on purpose.

The skill is your own, in development mode, so only Echo devices signed in
to the Amazon account that made it can use it. Nothing is published.

## How it's guarded

Amazon's servers call the app, so one path is open to the internet:
`https://<vm>.ts.net:8443/alexa` through Tailscale Funnel. Everything else
stays on the tailnet. A request only reaches the truck when:

- Amazon signed it (the certificate is fetched from Amazon's S3 folder
  and checked against the system's trusted roots),
- it's for your skill ID,
- and it was made in the last 150 seconds.

Lock and Stop engine need nothing more, like in the app. Start needs the
voice PIN (`RAM_CONNECT_ALEXA_START_PIN`), which is not your Ram PIN:
anyone near the speaker hears it. Three wrong voice PINs in 15 minutes stop
starting by voice for a while. Every command is in Activity, sent by
`alexa`.

## Setting it up

1. In the [Alexa developer console](https://developer.amazon.com/alexa/console/ask),
   sign in with the Amazon account your Echo uses and create a skill:
   - name it "My Truck";
   - pick the Custom model and "Provision your own" for the backend;
   - start from scratch;
   - choose your Echo's language, for example English (CA).
2. Under Interaction Model, open the JSON Editor and paste
   `deploy/alexa/interaction-model.json`. Save, then Build.
3. On the home server, open the way in:

   ```sh
   ~/ram-connect/terraform/scripts/alexa-funnel.sh
   ```

   It prints the endpoint, `https://<vm>.ts.net:8443/alexa`.
4. Under Endpoint, choose HTTPS and paste that address as the Default
   Region. For the certificate, choose "My development endpoint has a
   certificate from a trusted certificate authority". Save.
5. Copy the skill ID (it starts `amzn1.ask.skill.`) and add these to
   `~/.config/ram-connect/compose.env` on the VM:

   ```sh
   RAM_CONNECT_ALEXA_SKILL_ID=amzn1.ask.skill....
   # Four digits, not your Ram PIN. Leave it out and Alexa can't start the truck.
   RAM_CONNECT_ALEXA_START_PIN=....
   ```

   The VM's auto-deploy picks the change up within a minute. The log says
   `Alexa can lock the truck and stop the engine`.
6. Under Test, set testing to Development. Then try "ask my truck to lock"
   in the console, and on an Echo.

## Saying it

- "Alexa, ask my truck to lock."
- "Alexa, ask my truck to stop the engine."
- "Alexa, ask my truck to start." Alexa then asks "What's your voice PIN?",
  and you say the four digits.

## Saying it without "ask my truck"

A custom skill always needs its name ("ask my truck to …"). Alexa
Routines give the shorter phrases. In the Alexa app, go to More → Routines
→ +. For each phrase, choose When this happens → Voice and type the
phrase. Then choose Add action → Customized and type the command:

| Say "Alexa, …" | Customized command |
|---|---|
| lock my truck | ask my truck to lock |
| stop my truck | ask my truck to stop the engine |
| start my truck | ask my truck to start |

Whether Alexa still waits for the voice PIN after a routine starts the
skill is untested. If it doesn't, say "start my truck with 1234" instead;
`StartTruckIntent` takes the PIN in the phrase. Don't put the PIN inside
the routine itself, or anyone near the Echo can start the truck.

The app still needs its Ram PIN saved, since Alexa's commands go out with it.

To close the way in again, run `alexa-funnel.sh off` and empty
`RAM_CONNECT_ALEXA_SKILL_ID`.
