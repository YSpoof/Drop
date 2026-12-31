# cli-donation-reminder Specification

## Purpose

Asks CLI users now and then for a PIX contribution, only at the menu, where it does not interrupt a transfer.

## Requirements

### Requirement: Count of starts
The CLI SHALL add one to its `visitCount` at each start in interactive mode, with or without a role flag. Quick mode, `--help`, `--version` and starts that end with an error before a screen opens SHALL NOT count. The count and the reminder SHALL belong to the CLI alone: starts of the desktop app SHALL NOT change them.

#### Scenario: Interactive start
- **WHEN** the user runs `drop` or `drop --host` in a terminal
- **THEN** `cli.visitCount` in the configuration file grows by one

#### Scenario: Quick mode
- **WHEN** the user runs `drop --quick --host ./a.txt`
- **THEN** `cli.visitCount` does not change

#### Scenario: Desktop app
- **WHEN** the desktop app is started 25 times
- **THEN** the reminder of the CLI does not become due

### Requirement: Reminder due every 25 starts
The reminder SHALL be due when `visitCount` is at least 25 above `donationReminderAnchor`, and SHALL stay due until it is closed. Closing it SHALL set `donationReminderAnchor` to the current `visitCount`.

#### Scenario: First reminder
- **WHEN** the 25th interactive start opens the menu
- **THEN** the reminder is shown

#### Scenario: Next interval
- **WHEN** the reminder is closed at start 30
- **THEN** it is due again at start 55 and not before

#### Scenario: Several intervals passed
- **WHEN** 60 starts with `drop --host` pass without the menu being shown
- **THEN** one reminder is shown at the next menu, not two

### Requirement: Shown only at the menu
A due reminder SHALL be shown before the menu and nowhere else. It SHALL NOT be shown in quick mode, on the waiting screen or on the transfer screen. When it becomes due there, it SHALL stay due until the menu is shown.

#### Scenario: Quick mode
- **WHEN** the reminder is due and the user runs quick mode
- **THEN** nothing about it is printed and it stays due

#### Scenario: Started with a role flag
- **WHEN** the reminder is due and the user runs `drop --host`
- **THEN** the waiting screen opens without it, and it is shown when the user returns to the menu

### Requirement: Reminder content
The reminder SHALL show the title `Gostou do Drop?`, a sentence that Drop is free and a PIX helps to keep it going, the project's PIX key, and the actions `Copiar chave PIX` and `Fechar`. It SHALL NOT offer to stop future reminders.

#### Scenario: Close
- **WHEN** the user activates `Fechar`
- **THEN** the menu is shown and the reminder is no longer due

#### Scenario: Program ends while it is open
- **WHEN** the user presses Ctrl+C on the reminder
- **THEN** the program exits with code 0 and the reminder stays due

### Requirement: Copying the PIX key
Copying the key, in the reminder or in `Configurações`, SHALL show whether it worked, SHALL leave the screen open, and SHALL NOT close a due reminder.

#### Scenario: Copy works
- **WHEN** the user activates `Copiar chave PIX` in the reminder
- **THEN** the clipboard holds the key, the screen confirms it, and the reminder stays open

#### Scenario: Copy fails
- **WHEN** no clipboard tool works
- **THEN** the screen shows the error and not the confirmation
