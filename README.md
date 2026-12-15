# Secret Santa
Randomized gift exchange emailer.

Requires Go 1.22 or later. Run with `go run . config.json`.

Options go before the config file:

| Option | What it does |
|---|---|
| `-mark-sent id,id` | Marks those givers' emails as delivered after you've checked they arrived. |
| `-resend-unconfirmed` | Sends again any email whose delivery couldn't be confirmed. |

## How a run works

1. The data file is validated.
2. If `assignments_file` doesn't exist yet, a new draw is made and saved there **before any email is sent**. If it exists, that saved draw is reused.
3. Every email is rendered before any is sent.
4. Emails are sent one by one, and each is marked as sent in `assignments_file` as soon as the mail server accepts it. If the server refuses one, fix the problem and run the program again: only the unsent emails go out, and nobody's pairing changes.
5. If the connection drops after the whole email reached the server but before it replied, the email may or may not have been delivered. It's marked unconfirmed, the rest still go out, and it is **not** sent again on later runs. Ask that person whether it arrived, then run with `-mark-sent <giver id>` if it did, or `-resend-unconfirmed` to send it again. The run ends with an error naming the giver ids until each one is settled.

To draw again from scratch, delete `assignments_file`. Every time a saved draw is reused, all the pairing rules are checked again against the current data file and settings. The draw is refused if:

- people were added or removed since it was made,
- any pairing now breaks a rule, for example because an `actor_id` or email changed so that someone would receive the email naming them as the recipient, or
- anything that affects the draw (an `actor_id`, email, address or `allow_same_residence_exchange`) changed and no email from it has gone out yet. Delete `assignments_file` to draw again with the current details.

If some emails already went out and you then fix a detail such as a mistyped address, the draw is kept as long as every pairing still passes the rules, since redrawing would give the people already emailed the wrong pairings.

With `smtp.enabled` set to `false` the program makes and saves the draw without sending anything, so you can check the HTML first and send the same draw later.

**Privacy:** `assignments_file` and the `output_html` folder both show every pairing. If you are also taking part, don't open them. Both are listed in `.gitignore`.

### Who can be paired

- Nobody draws themselves.
- With `allow_same_residence_exchange` off, nobody draws someone from their own household. A household is the full mailing address (street, city, state, zip), compared ignoring case, spacing and punctuation.
- If a person has an `actor_id`, their email goes to the actor instead, and they will never draw their own actor. Otherwise the actor would read the email that names them as the recipient and learn who their Secret Santa is.
- Two people may share an email address only when one buys on behalf of the other (one's `actor_id` is the other's `id`). Any other shared address stops the run before the draw. Addresses are compared ignoring case, spacing, display names and any "+tag" before the @ (so `fam+mom@x.com` and `fam@x.com` count as one address). Dots are not ignored. A shared on-behalf pair never draws each other, since both read the same inbox.
- Impossible setups are reported up front, for example fewer than 2 people, or one household with more than half the participants while same-household pairs are off.

## Configuration JSON

| Field                                 | Type    | Description                                                         | Example                                   |
|---------------------------------------|---------|---------------------------------------------------------------------|-------------------------------------------|
| `data_file`                           | string  | the file name that contains the addresses and people                | `"example_data.json"`                     |
| `html_template_file`                  | string  | html email template file name.                                      | `"example_template.html"`                 |
| `assignments_file`                    | string  | where the draw and sent status are saved (default `assignments.json`) | `"assignments.json"`                    |
| `enable_debug_messages`               | boolean | writes debug messages to the console (never prints who drew whom)   | `true`                                    |
| `write_html_files`                    | boolean | writes processed template html files to the `output_html` directory (these show every pairing) | `true`                                    |
| `rules.allow_same_residence_exchange` | boolean | allow gift exchanges to occur in the same household                 | `false`                                   |
| `smtp.enabled`                        | boolean | enables sending of the emails                                       | `true`                                    |
| `smtp.host`                           | string  | SMTP server host                                                    | `"in-v3.mailjet.com"`                     |
| `smtp.port`                           | int     | SMTP server port                                                    | `587`                                     |
| `smtp.user_name`                      | string  | SMTP plain auth user name                                           | `"generatedAPIKey1234"`                   |
| `smtp.password`                       | string  | SMTP plain auth password. The `SECRET_SANTA_SMTP_PASSWORD` environment variable overrides it, so the real password can stay out of this file. | `"generatedAPIPassword5555"`              |
| `smtp.sender_email`                   | string  | Email `From` field on emails sent                                   | `"Secret Santa <santa@customdomain.com>"` |
| `smtp.subject`                        | string  | Email `Subject` field on emails sent                                | `"2022 Secret Santa!"`                    |

### Example
```json
{
  "data_file": "example_data.json",
  "html_template_file": "example_template.html",
  "enable_debug_messages": true,
  "write_html_files": true,
  "assignments_file": "assignments.json",
  "rules": {
    "allow_same_residence_exchange": false
  },
  "smtp": {
    "enabled" : false,
    "host" : "in-v3.mailjet.com",
    "port" : 587,
    "user_name" : "your_username",
    "password" : "secure_password",
    "sender_email": "Secret Santa <secretsanta@host.com>",
    "subject": "Secret Santa!"
  }
}
```

## Data File Format
| Field                   | Type   | Description                                                                                                                                | Example            |
|-------------------------|--------|--------------------------------------------------------------------------------------------------------------------------------------------|--------------------|
| `address`               | string | mailing street address                                                                                                                     | `"45 Beach Ave."`  |
| `city`                  | string | mailing city                                                                                                                               | `"Atlanta"`        |
| `state`                 | string | mailing state                                                                                                                              | `"GA"`             |
| `zipcode`               | string | mailing state                                                                                                                              | `"30303"`          |
| `residents.id`          | string | a unique string used to identify people.                                                                                                   | `"jonathan_wise"`  |
| `residents.first_name`  | string | participant's first name                                                                                                                   | `"Jon"`            |
| `residents.last_name`   | string | participant's last name                                                                                                                    | `"Wise"`           |
| `residents.public_name` | string | when the official name used to send mail is different from what a person is normally called                                                | `"Jonathan Wise"`  |
| `residents.email`       | string | participant's email. Must be a valid address.                                                                                                                     | `"jigsaw@aol.com"` |
| `residents.actor_id`    | string | in cases where someone needs assistance, the `actor_id` is the `id` of another person who will receive the email on this person's behalf.  | `"elizabeth_wise"`   |

### Example
```json
[
  {
    "address" : "45 Beech Ave.",
    "city": "Atlanta",
    "state": "GA",
    "zipcode": "30303",
    "residents": [
      {
        "id": "jonathan_wise",
        "first_name": "Jon",
        "last_name": "Wise",
        "public_name": "Jonathan Wise",
        "email": "jigsaw@aol.com",
        "actor_id": "elizabeth_wise"
      },
      {
        "id": "elizabeth_wise",
        "first_name":"Liz",
        "last_name": "Wise",
        "public_name": "Elizabeth Wise",
        "email": "ournews@yahoo.com"
      }
    ]
  },
  {
    "address": "17 Blue Spring St",
    "city": "Harrison Township",
    "state": "MI",
    "zipcode": "48045",
    "residents": [
      {
        "id": "brett_curry",
        "first_name": "Brett",
        "last_name": "Curry",
        "public_name": "Brett Curry",
        "email": "yankees2232@outlook.com"
      },
      {
        "id": "caroline_curry",
        "first_name": "Caroline",
        "last_name": "Curry",
        "public_name": "Caroline Curry",
        "email": "seamonkey22@gmail.com"
      },
      {
        "id": "matias_curry",
        "first_name": "Matt",
        "last_name": "Curry",
        "public_name": "Matias Curry",
        "email": "bulbasaur123@gmail.com"
      }
    ]
  }
]
```


## HTML Templating
The templating payload is comprised of three main values. The primary payload is the `SecretSantaAssignment` type which is comprised of
three values. To insert a value into the HTML page, use `{{.?}}` to insert values. For example `{{.To.Person.FirstName}}`.

### SecretSantaAssignment
| Name    | Type       | Description                                                      |
|---------|------------|------------------------------------------------------------------|
| `To`    | `Resident` | Recipient of the secret santa present                            |
| `From`  | `Resident` | Secret Santa                                                     |
| `Actor` | `Resident` | Secret Santa's actor who is acting on behalf of the Secret Santa |

### Resident
| Name      | Type       | Description                                         |
|-----------|------------|-----------------------------------------------------|
| `Person`  | `Person`   | Person information                                  |
| `Address` | `Address`  | Person mailing address                              |

### Person
| Name         | Type   | Description      |
|--------------|--------|------------------|
| `Id`         | string | Person unique id |
| `ActorId`    | string | Actor id         |
| `FirstName`  | string | First Name       |
| `LastName`   | string | Last Name        |
| `PublicName` | string | Public Name      |
| `Email`      | string | Email address    |

### `Address`
| Field                      | Type   | Description            |
|----------------------------|--------|------------------------|
| `Address`                  | string | mailing street address |
| `City`                     | string | mailing city           |
| `State`                    | string | mailing state          |
| `Zipcode`                  | string | mailing state          |

### Examples

```html
<html>
<body>
Hello {{.From.Person.FirstName}}!

You are {{.To.Person.FirstName}}'s Secret Santa!

Please send your gift to
{{.To.Person.PublicName}}
{{.To.Address.Address}}
{{.To.Address.City}}, {{.To.Address.State}} {{.To.Address.Zipcode}}
</body>
</html>
```