# How YNAB works

Sources: ynab.com/method, ynab.com/the-new-rules, support.ynab.com (Credit
Card Payments, Underfunded, Targets, Paired Targets, Paying Down a Credit
Card Balance Over Time), api.ynab.com.

## The idea

YNAB is zero-based envelope budgeting. You budget only money that exists
now, not expected income. Every euro on budget accounts gets a job (a
category) until "Ready to Assign" (RTA) is 0.

The four rules (YNAB now phrases them as questions, the substance is the same):

1. **Give every dollar a job.** Ask: what must this money do before I get
   paid again? Assign it to categories until RTA is 0.
2. **Embrace your true expenses.** Break large, irregular costs (car tax,
   yearly subscriptions, insurance, repairs) into monthly amounts. Save for
   them in a category before they come due.
3. **Roll with the punches.** Overspent? Move money from another category.
   The plan changes, it does not fail.
4. **Age your money.** Spend money that is older. "Age of money" is how long
   a euro stays before it is spent. Aim for 30+ days, so this month's bills
   are paid with last month's income.

## Core objects

- **Plan** (formerly "budget").
- **Accounts.** On budget (checking, savings, cash, credit cards, lines of
  credit): their money is in the plan. Tracking/off budget (loans,
  investments, `otherLiability`, `otherDebt`): only the balance shows, no
  category. Transfers between on-budget accounts need no category. A
  transfer from an on-budget account to a tracking account needs a category
  (it is spending from the plan's point of view).
- **Categories** in category groups. Per month each has **Assigned**,
  **Activity** (spending, negative) and **Available** (rolls over to next
  month). Available > 0 rolls over. Negative Available (overspending):
  - cash overspending (from a checking/cash account) is taken from next
    month's RTA;
  - credit overspending (from a credit card) becomes card debt: the
    payment category is not funded for it.
- **Ready to Assign.** Inflows categorized "Inflow: Ready to Assign" land
  here. Negative RTA means more is assigned than exists: take money back from
  categories. Assigning in future months reduces the RTA shown for the
  current month too.
- **Transactions.** Date, payee, category, memo, amount (outflow negative),
  flag color, cleared status (`uncleared`, `cleared`, `reconciled`) and
  approved. Imported transactions arrive unapproved; you approve them after
  checking. Splits divide one transaction across categories; a split part can
  also be a transfer to another account.
- **Reconcile.** Compare the cleared balance with the bank, lock cleared
  transactions as `reconciled`. Reconciled transactions are history; do not
  change them.

## Scheduling

- A **scheduled transaction** is a future transaction with a next date and a
  frequency: `never` (one-off), `daily`, `weekly`, `everyOtherWeek`,
  `twiceAMonth`, `every4Weeks`, `monthly`, `everyOtherMonth`,
  `every3Months`, `every4Months`, `twiceAYear`, `yearly`, `everyOtherYear`.
  Next date at most 5 years ahead.
- On its date YNAB enters it in the register as a real transaction,
  uncleared, and moves the schedule to the next occurrence (a `never` one
  disappears). The bank booking later clears it (by matching, or here by
  `ynab tx sync`).
- Scheduled outflows count for the **Underfunded** view and auto-assign:
  a category with an upcoming scheduled outflow and too little Available
  shows yellow ("upcoming"). Scheduled income does not count as money: it
  only becomes assignable when it is entered.
- The API can neither create split scheduled transactions nor change
  their parts or amount; only date, memo, flag and frequency. Split
  schedules are made and changed in the YNAB app. Never delete one to
  "recreate" it.
- In the app a future date turns a transaction into a scheduled one. The
  API rejects future dates on transactions: use the scheduled endpoint
  (`ynab scheduled create`).
- Real split transactions: the API ignores changes to their amount and
  date.

## Targets (goals)

- Targets tell YNAB what a category needs: "Needed for spending" (monthly,
  weekly, yearly, by date), "Savings balance" by date, "Monthly savings
  builder", and for payment categories of debt accounts "Pay specific amount
  monthly" / "Pay off balance by date".
- A monthly target also applies to the current month: a raised target makes
  the current month look underfunded.
- API/CLI: `categories update --goal-target`, `--goal-date`,
  `--goal-frequency`, `--goal-needs-whole-amount`, `--no-goal`. Snoozing is
  not possible through the API.
- Underfunded order (YNAB auto-assign): targets/schedules due soonest first;
  credit card payment targets and payment schedules come late.

## Credit cards and loans

- Each credit card / line of credit gets a **payment category** in "Credit
  Card Payments". Spending on the card from a funded category moves that
  amount into the payment category automatically. Available in the payment
  category is what you can pay to the card.
- Paying the card is a **transfer** from checking to the card. It takes
  money out of the payment category, not a spending category.
- Debt carried from before YNAB is not funded by spending: assign to the
  payment category directly (with "Pay specific amount monthly").
- Interest/fees: a split of the installment: interest to an expense category,
  principal as transfer to the debt account.
- Installment buys (buy now pay later, store cards): the purchase is
  spending on the "card" account; each installment is a transfer from
  checking into it.

## Matching

- An imported booking matches a manually entered/scheduled transaction in
  YNAB when the amount is the same and the dates are at most 10 days apart.
- The sync of this repo in mode rules does its own matching instead; see
  `sync.md`.

## API facts

- Amounts in milliunits: 12.34 EUR = 12340. The CLI takes decimals.
- `import_id` (`YNAB:<milliunits>:<date>:<n>`) makes YNAB skip duplicates.
  Without an import id a transaction is "user-entered" and can be matched.
- Rate limit: 200 requests per hour per token. Prefer one list call over
  many get calls.
