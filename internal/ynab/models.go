package ynab

// The types below follow the schemas of the YNAB API (OpenAPI spec 1.95.0).
// Field names are the JSON names of the API, so JSON and YAML output show the
// data as the API returns it. Amounts are milliunits: 1000 is one unit of the
// plan's currency. Nullable fields are pointers.

// User is the user the access token belongs to.
type User struct {
	ID string `json:"id"`
}

// DateFormat is how a plan writes dates.
type DateFormat struct {
	Format string `json:"format"`
}

// CurrencyFormat is how a plan writes amounts.
type CurrencyFormat struct {
	ISOCode          string `json:"iso_code"`
	ExampleFormat    string `json:"example_format"`
	DecimalDigits    int    `json:"decimal_digits"`
	DecimalSeparator string `json:"decimal_separator"`
	SymbolFirst      bool   `json:"symbol_first"`
	GroupSeparator   string `json:"group_separator"`
	CurrencySymbol   string `json:"currency_symbol"`
	DisplaySymbol    bool   `json:"display_symbol"`
}

// PlanSummary is a plan (budget) as listed.
type PlanSummary struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	LastModifiedOn string          `json:"last_modified_on,omitempty"`
	FirstMonth     string          `json:"first_month,omitempty"`
	LastMonth      string          `json:"last_month,omitempty"`
	DateFormat     *DateFormat     `json:"date_format,omitempty"`
	CurrencyFormat *CurrencyFormat `json:"currency_format,omitempty"`
	Accounts       []Account       `json:"accounts,omitempty"`
}

// PlanDetail is a whole plan with every entity in it.
type PlanDetail struct {
	ID                       string                       `json:"id"`
	Name                     string                       `json:"name"`
	LastModifiedOn           string                       `json:"last_modified_on,omitempty"`
	FirstMonth               string                       `json:"first_month,omitempty"`
	LastMonth                string                       `json:"last_month,omitempty"`
	DateFormat               *DateFormat                  `json:"date_format,omitempty"`
	CurrencyFormat           *CurrencyFormat              `json:"currency_format,omitempty"`
	Accounts                 []Account                    `json:"accounts,omitempty"`
	Payees                   []Payee                      `json:"payees,omitempty"`
	PayeeLocations           []PayeeLocation              `json:"payee_locations,omitempty"`
	CategoryGroups           []CategoryGroup              `json:"category_groups,omitempty"`
	Categories               []Category                   `json:"categories,omitempty"`
	Months                   []MonthDetail                `json:"months,omitempty"`
	Transactions             []TransactionSummary         `json:"transactions,omitempty"`
	Subtransactions          []SubTransaction             `json:"subtransactions,omitempty"`
	ScheduledTransactions    []ScheduledTransactionDetail `json:"scheduled_transactions,omitempty"`
	ScheduledSubtransactions []ScheduledSubTransaction    `json:"scheduled_subtransactions,omitempty"`
}

// PlanSettings are the formats of a plan.
type PlanSettings struct {
	DateFormat     DateFormat     `json:"date_format"`
	CurrencyFormat CurrencyFormat `json:"currency_format"`
}

// AccountType is the kind of an account.
type AccountType string

// The account types the API knows. Only some of them can be created.
const (
	AccountChecking       AccountType = "checking"
	AccountSavings        AccountType = "savings"
	AccountCash           AccountType = "cash"
	AccountCreditCard     AccountType = "creditCard"
	AccountLineOfCredit   AccountType = "lineOfCredit"
	AccountOtherAsset     AccountType = "otherAsset"
	AccountOtherLiability AccountType = "otherLiability"
	AccountMortgage       AccountType = "mortgage"
	AccountAutoLoan       AccountType = "autoLoan"
	AccountStudentLoan    AccountType = "studentLoan"
	AccountPersonalLoan   AccountType = "personalLoan"
	AccountMedicalDebt    AccountType = "medicalDebt"
	AccountOtherDebt      AccountType = "otherDebt"
)

// SaveAccountTypes are the account types createAccount accepts.
var SaveAccountTypes = []string{"checking", "savings", "cash", "creditCard", "otherAsset", "otherLiability"}

// Account is an account of a plan.
type Account struct {
	ID                        string           `json:"id"`
	Name                      string           `json:"name"`
	Type                      AccountType      `json:"type"`
	OnBudget                  bool             `json:"on_budget"`
	Closed                    bool             `json:"closed"`
	Note                      *string          `json:"note"`
	Balance                   int64            `json:"balance"`
	ClearedBalance            int64            `json:"cleared_balance"`
	UnclearedBalance          int64            `json:"uncleared_balance"`
	TransferPayeeID           *string          `json:"transfer_payee_id"`
	DirectImportLinked        bool             `json:"direct_import_linked"`
	DirectImportInError       bool             `json:"direct_import_in_error"`
	LastReconciledAt          *string          `json:"last_reconciled_at"`
	DebtOriginalBalance       *int64           `json:"debt_original_balance"`
	DebtInterestRates         map[string]int64 `json:"debt_interest_rates"`
	DebtMinimumPayments       map[string]int64 `json:"debt_minimum_payments"`
	DebtEscrowAmounts         map[string]int64 `json:"debt_escrow_amounts"`
	Deleted                   bool             `json:"deleted"`
	BalanceFormatted          string           `json:"balance_formatted,omitempty"`
	BalanceCurrency           float64          `json:"balance_currency,omitempty"`
	ClearedBalanceFormatted   string           `json:"cleared_balance_formatted,omitempty"`
	ClearedBalanceCurrency    float64          `json:"cleared_balance_currency,omitempty"`
	UnclearedBalanceFormatted string           `json:"uncleared_balance_formatted,omitempty"`
	UnclearedBalanceCurrency  float64          `json:"uncleared_balance_currency,omitempty"`
}

// SaveAccount is a new account.
type SaveAccount struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Balance int64  `json:"balance"`
}

// PostAccountWrapper is the body of createAccount.
type PostAccountWrapper struct {
	Account SaveAccount `json:"account"`
}

// CategoryGroup is a group of categories.
type CategoryGroup struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Hidden   bool   `json:"hidden"`
	Internal bool   `json:"internal"`
	Deleted  bool   `json:"deleted"`
}

// CategoryGroupWithCategories is a category group with its categories.
type CategoryGroupWithCategories struct {
	CategoryGroup
	Categories []Category `json:"categories"`
}

// Category is a category, with its amounts for one month.
type Category struct {
	ID                         string   `json:"id"`
	CategoryGroupID            string   `json:"category_group_id"`
	CategoryGroupName          string   `json:"category_group_name,omitempty"`
	Name                       string   `json:"name"`
	Hidden                     bool     `json:"hidden"`
	Internal                   bool     `json:"internal"`
	OriginalCategoryGroupID    *string  `json:"original_category_group_id"`
	Note                       *string  `json:"note"`
	Budgeted                   int64    `json:"budgeted"`
	Activity                   int64    `json:"activity"`
	Balance                    int64    `json:"balance"`
	GoalType                   *string  `json:"goal_type"`
	GoalNeedsWholeAmount       *bool    `json:"goal_needs_whole_amount"`
	GoalDay                    *int     `json:"goal_day"`
	GoalCadence                *int     `json:"goal_cadence"`
	GoalCadenceFrequency       *int     `json:"goal_cadence_frequency"`
	GoalCreationMonth          *string  `json:"goal_creation_month"`
	GoalTarget                 *int64   `json:"goal_target"`
	GoalTargetMonth            *string  `json:"goal_target_month"`
	GoalTargetDate             *string  `json:"goal_target_date"`
	GoalPercentageComplete     *int     `json:"goal_percentage_complete"`
	GoalMonthsToBudget         *int     `json:"goal_months_to_budget"`
	GoalUnderFunded            *int64   `json:"goal_under_funded"`
	GoalOverallFunded          *int64   `json:"goal_overall_funded"`
	GoalOverallLeft            *int64   `json:"goal_overall_left"`
	GoalSnoozedAt              *string  `json:"goal_snoozed_at"`
	Deleted                    bool     `json:"deleted"`
	BalanceFormatted           string   `json:"balance_formatted,omitempty"`
	BalanceCurrency            float64  `json:"balance_currency,omitempty"`
	ActivityFormatted          string   `json:"activity_formatted,omitempty"`
	ActivityCurrency           float64  `json:"activity_currency,omitempty"`
	BudgetedFormatted          string   `json:"budgeted_formatted,omitempty"`
	BudgetedCurrency           float64  `json:"budgeted_currency,omitempty"`
	GoalTargetFormatted        *string  `json:"goal_target_formatted,omitempty"`
	GoalTargetCurrency         *float64 `json:"goal_target_currency,omitempty"`
	GoalUnderFundedFormatted   *string  `json:"goal_under_funded_formatted,omitempty"`
	GoalUnderFundedCurrency    *float64 `json:"goal_under_funded_currency,omitempty"`
	GoalOverallFundedFormatted *string  `json:"goal_overall_funded_formatted,omitempty"`
	GoalOverallFundedCurrency  *float64 `json:"goal_overall_funded_currency,omitempty"`
	GoalOverallLeftFormatted   *string  `json:"goal_overall_left_formatted,omitempty"`
	GoalOverallLeftCurrency    *float64 `json:"goal_overall_left_currency,omitempty"`
}

// SaveCategory holds the fields of a category to create or change. Nil
// pointers and zero Nullable fields are left out of the request; a Null field
// clears what it names.
type SaveCategory struct {
	Name                 Nullable[string] `json:"name,omitzero"`
	Note                 Nullable[string] `json:"note,omitzero"`
	CategoryGroupID      *string          `json:"category_group_id,omitempty"`
	GoalTarget           Nullable[int64]  `json:"goal_target,omitzero"`
	GoalTargetDate       Nullable[string] `json:"goal_target_date,omitzero"`
	GoalNeedsWholeAmount Nullable[bool]   `json:"goal_needs_whole_amount,omitzero"`
	GoalFrequency        *string          `json:"goal_frequency,omitempty"`
}

// GoalFrequencies are the values of SaveCategory.GoalFrequency.
var GoalFrequencies = []string{"monthly", "weekly", "yearly"}

// CategoryWrapper is the body of createCategory and updateCategory.
type CategoryWrapper struct {
	Category SaveCategory `json:"category"`
}

// SaveMonthCategory is the assigned amount of a category in one month.
type SaveMonthCategory struct {
	Budgeted int64 `json:"budgeted"`
}

// MonthCategoryWrapper is the body of updateMonthCategory.
type MonthCategoryWrapper struct {
	Category SaveMonthCategory `json:"category"`
}

// SaveCategoryGroup is a category group to create or rename.
type SaveCategoryGroup struct {
	Name string `json:"name"`
}

// CategoryGroupWrapper is the body of createCategoryGroup and
// updateCategoryGroup.
type CategoryGroupWrapper struct {
	CategoryGroup SaveCategoryGroup `json:"category_group"`
}

// Payee is a payee of a plan.
type Payee struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	TransferAccountID *string `json:"transfer_account_id"`
	Deleted           bool    `json:"deleted"`
	Hidden            bool    `json:"hidden"`
	Categorization    string  `json:"categorization"`
	DefaultCategoryID *string `json:"default_category_id"`
}

// PayeeCategorizations are the values of Payee.Categorization.
var PayeeCategorizations = []string{"history", "fixed", "none"}

// PostPayee is a new payee.
type PostPayee struct {
	Name string `json:"name"`
}

// PostPayeeWrapper is the body of createPayee.
type PostPayeeWrapper struct {
	Payee PostPayee `json:"payee"`
}

// SavePayee holds the fields of a payee to change.
type SavePayee struct {
	Name              *string          `json:"name,omitempty"`
	Hidden            *bool            `json:"hidden,omitempty"`
	Categorization    *string          `json:"categorization,omitempty"`
	DefaultCategoryID Nullable[string] `json:"default_category_id,omitzero"`
}

// PatchPayeeWrapper is the body of updatePayee.
type PatchPayeeWrapper struct {
	Payee SavePayee `json:"payee"`
}

// PayeeLocation is a place a payee was used at.
type PayeeLocation struct {
	ID        string `json:"id"`
	PayeeID   string `json:"payee_id"`
	Latitude  string `json:"latitude"`
	Longitude string `json:"longitude"`
	Deleted   bool   `json:"deleted"`
}

// MonthSummary is a plan month without its categories.
type MonthSummary struct {
	Month                 string  `json:"month"`
	Note                  *string `json:"note"`
	Income                int64   `json:"income"`
	Budgeted              int64   `json:"budgeted"`
	Activity              int64   `json:"activity"`
	ToBeBudgeted          int64   `json:"to_be_budgeted"`
	AgeOfMoney            *int    `json:"age_of_money"`
	Deleted               bool    `json:"deleted"`
	IncomeFormatted       string  `json:"income_formatted,omitempty"`
	IncomeCurrency        float64 `json:"income_currency,omitempty"`
	BudgetedFormatted     string  `json:"budgeted_formatted,omitempty"`
	BudgetedCurrency      float64 `json:"budgeted_currency,omitempty"`
	ActivityFormatted     string  `json:"activity_formatted,omitempty"`
	ActivityCurrency      float64 `json:"activity_currency,omitempty"`
	ToBeBudgetedFormatted string  `json:"to_be_budgeted_formatted,omitempty"`
	ToBeBudgetedCurrency  float64 `json:"to_be_budgeted_currency,omitempty"`
}

// MonthDetail is a plan month with its categories.
type MonthDetail struct {
	MonthSummary
	Categories []Category `json:"categories"`
}

// TransactionSummary is a transaction without names, as in a whole plan.
type TransactionSummary struct {
	ID                      string  `json:"id"`
	Date                    string  `json:"date"`
	Amount                  int64   `json:"amount"`
	Memo                    *string `json:"memo"`
	Cleared                 string  `json:"cleared"`
	Approved                bool    `json:"approved"`
	FlagColor               *string `json:"flag_color"`
	FlagName                *string `json:"flag_name"`
	AccountID               string  `json:"account_id"`
	PayeeID                 *string `json:"payee_id"`
	CategoryID              *string `json:"category_id"`
	TransferAccountID       *string `json:"transfer_account_id"`
	TransferTransactionID   *string `json:"transfer_transaction_id"`
	MatchedTransactionID    *string `json:"matched_transaction_id"`
	ImportID                *string `json:"import_id"`
	ImportPayeeName         *string `json:"import_payee_name"`
	ImportPayeeNameOriginal *string `json:"import_payee_name_original"`
	DebtTransactionType     *string `json:"debt_transaction_type"`
	Deleted                 bool    `json:"deleted"`
	AmountFormatted         string  `json:"amount_formatted,omitempty"`
	AmountCurrency          float64 `json:"amount_currency,omitempty"`
}

// TransactionDetail is a transaction with the names of what it refers to.
type TransactionDetail struct {
	TransactionSummary
	AccountName     string           `json:"account_name"`
	PayeeName       *string          `json:"payee_name"`
	CategoryName    *string          `json:"category_name"`
	Subtransactions []SubTransaction `json:"subtransactions"`
}

// HybridTransaction is a transaction or a subtransaction, as listed by
// category or payee.
type HybridTransaction struct {
	TransactionSummary
	Type                string  `json:"type"`
	ParentTransactionID *string `json:"parent_transaction_id"`
	AccountName         string  `json:"account_name"`
	PayeeName           *string `json:"payee_name"`
	CategoryName        *string `json:"category_name"`
}

// SubTransaction is one part of a split transaction.
type SubTransaction struct {
	ID                    string  `json:"id"`
	TransactionID         string  `json:"transaction_id"`
	Amount                int64   `json:"amount"`
	Memo                  *string `json:"memo"`
	PayeeID               *string `json:"payee_id"`
	PayeeName             *string `json:"payee_name"`
	CategoryID            *string `json:"category_id"`
	CategoryName          *string `json:"category_name"`
	TransferAccountID     *string `json:"transfer_account_id"`
	TransferTransactionID *string `json:"transfer_transaction_id"`
	Deleted               bool    `json:"deleted"`
	AmountFormatted       string  `json:"amount_formatted,omitempty"`
	AmountCurrency        float64 `json:"amount_currency,omitempty"`
}

// ClearedStatuses are the values of a transaction's cleared field.
var ClearedStatuses = []string{"cleared", "uncleared", "reconciled"}

// FlagColors are the values of a transaction's flag_color field; the empty
// string removes a flag.
var FlagColors = []string{"red", "orange", "yellow", "green", "blue", "purple"}

// TransactionTypes are the values of the type filter of the transaction
// listings.
var TransactionTypes = []string{"uncategorized", "unapproved"}

// SaveSubTransaction is one part of a split transaction to create.
type SaveSubTransaction struct {
	Amount     int64            `json:"amount"`
	PayeeID    Nullable[string] `json:"payee_id,omitzero"`
	PayeeName  Nullable[string] `json:"payee_name,omitzero"`
	CategoryID Nullable[string] `json:"category_id,omitzero"`
	Memo       Nullable[string] `json:"memo,omitzero"`
}

// SaveTransaction holds the fields of a transaction to create or change.
// ID and ImportID identify the transaction in a bulk update; ImportID also
// marks a new transaction as imported.
type SaveTransaction struct {
	ID              Nullable[string]     `json:"id,omitzero"`
	ImportID        Nullable[string]     `json:"import_id,omitzero"`
	AccountID       *string              `json:"account_id,omitempty"`
	Date            *string              `json:"date,omitempty"`
	Amount          *int64               `json:"amount,omitempty"`
	PayeeID         Nullable[string]     `json:"payee_id,omitzero"`
	PayeeName       Nullable[string]     `json:"payee_name,omitzero"`
	CategoryID      Nullable[string]     `json:"category_id,omitzero"`
	Memo            Nullable[string]     `json:"memo,omitzero"`
	Cleared         *string              `json:"cleared,omitempty"`
	Approved        *bool                `json:"approved,omitempty"`
	FlagColor       Nullable[string]     `json:"flag_color,omitzero"`
	Subtransactions []SaveSubTransaction `json:"subtransactions,omitempty"`
}

// PostTransactionsWrapper is the body of createTransaction: one transaction
// or several.
type PostTransactionsWrapper struct {
	Transaction  *SaveTransaction  `json:"transaction,omitempty"`
	Transactions []SaveTransaction `json:"transactions,omitempty"`
}

// PatchTransactionsWrapper is the body of updateTransactions.
type PatchTransactionsWrapper struct {
	Transactions []SaveTransaction `json:"transactions"`
}

// PutTransactionWrapper is the body of updateTransaction.
type PutTransactionWrapper struct {
	Transaction SaveTransaction `json:"transaction"`
}

// SaveTransactionsResult is what creating or changing transactions returns.
type SaveTransactionsResult struct {
	TransactionIDs     []string            `json:"transaction_ids"`
	Transaction        *TransactionDetail  `json:"transaction,omitempty"`
	Transactions       []TransactionDetail `json:"transactions,omitempty"`
	DuplicateImportIDs []string            `json:"duplicate_import_ids,omitempty"`
	ServerKnowledge    int64               `json:"server_knowledge"`
}

// ScheduledFrequencies are the values of a scheduled transaction's frequency.
var ScheduledFrequencies = []string{"never", "daily", "weekly", "everyOtherWeek", "twiceAMonth",
	"every4Weeks", "monthly", "everyOtherMonth", "every3Months", "every4Months", "twiceAYear",
	"yearly", "everyOtherYear"}

// ScheduledTransactionDetail is a scheduled transaction.
type ScheduledTransactionDetail struct {
	ID                string                    `json:"id"`
	DateFirst         string                    `json:"date_first"`
	DateNext          string                    `json:"date_next"`
	Frequency         string                    `json:"frequency"`
	Amount            int64                     `json:"amount"`
	Memo              *string                   `json:"memo"`
	FlagColor         *string                   `json:"flag_color"`
	FlagName          *string                   `json:"flag_name"`
	AccountID         string                    `json:"account_id"`
	PayeeID           *string                   `json:"payee_id"`
	CategoryID        *string                   `json:"category_id"`
	TransferAccountID *string                   `json:"transfer_account_id"`
	Deleted           bool                      `json:"deleted"`
	AmountFormatted   string                    `json:"amount_formatted,omitempty"`
	AmountCurrency    float64                   `json:"amount_currency,omitempty"`
	AccountName       string                    `json:"account_name,omitempty"`
	PayeeName         *string                   `json:"payee_name,omitempty"`
	CategoryName      *string                   `json:"category_name,omitempty"`
	Subtransactions   []ScheduledSubTransaction `json:"subtransactions,omitempty"`
}

// ScheduledSubTransaction is one part of a split scheduled transaction.
type ScheduledSubTransaction struct {
	ID                     string  `json:"id"`
	ScheduledTransactionID string  `json:"scheduled_transaction_id"`
	Amount                 int64   `json:"amount"`
	Memo                   *string `json:"memo"`
	PayeeID                *string `json:"payee_id"`
	PayeeName              *string `json:"payee_name,omitempty"`
	CategoryID             *string `json:"category_id"`
	CategoryName           *string `json:"category_name,omitempty"`
	TransferAccountID      *string `json:"transfer_account_id"`
	Deleted                bool    `json:"deleted"`
	AmountFormatted        string  `json:"amount_formatted,omitempty"`
	AmountCurrency         float64 `json:"amount_currency,omitempty"`
}

// SaveScheduledTransaction is a scheduled transaction to create or replace.
type SaveScheduledTransaction struct {
	AccountID  string           `json:"account_id"`
	Date       string           `json:"date"`
	Amount     *int64           `json:"amount,omitempty"`
	PayeeID    Nullable[string] `json:"payee_id,omitzero"`
	PayeeName  Nullable[string] `json:"payee_name,omitzero"`
	CategoryID Nullable[string] `json:"category_id,omitzero"`
	Memo       Nullable[string] `json:"memo,omitzero"`
	FlagColor  Nullable[string] `json:"flag_color,omitzero"`
	Frequency  *string          `json:"frequency,omitempty"`
}

// ScheduledTransactionWrapper is the body of createScheduledTransaction and
// updateScheduledTransaction.
type ScheduledTransactionWrapper struct {
	ScheduledTransaction SaveScheduledTransaction `json:"scheduled_transaction"`
}

// MoneyMovement is money moved between categories.
type MoneyMovement struct {
	ID                   string  `json:"id"`
	Month                *string `json:"month"`
	MovedAt              *string `json:"moved_at"`
	Note                 *string `json:"note"`
	MoneyMovementGroupID *string `json:"money_movement_group_id"`
	PerformedByUserID    *string `json:"performed_by_user_id"`
	FromCategoryID       *string `json:"from_category_id"`
	ToCategoryID         *string `json:"to_category_id"`
	Amount               int64   `json:"amount"`
	AmountFormatted      string  `json:"amount_formatted,omitempty"`
	AmountCurrency       float64 `json:"amount_currency,omitempty"`
}

// MoneyMovementGroup is a set of money movements done together.
type MoneyMovementGroup struct {
	ID                string  `json:"id"`
	GroupCreatedAt    string  `json:"group_created_at"`
	Month             string  `json:"month"`
	Note              *string `json:"note"`
	PerformedByUserID *string `json:"performed_by_user_id"`
}
