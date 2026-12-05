package ynab

import (
	"context"
	"net/http"
	"net/url"
)

// One method per operation of the API, named after its operationId. A planID
// may be a plan's id, "last-used" or "default".

// GetUser returns the user the token belongs to (getUser).
func (c *Client) GetUser(ctx context.Context) (User, error) {
	var out struct {
		User User `json:"user"`
	}
	err := c.do(ctx, http.MethodGet, "/user", nil, nil, &out)
	return out.User, err
}

// PlansResult is what GetPlans returns.
type PlansResult struct {
	Plans       []PlanSummary `json:"plans"`
	DefaultPlan *PlanSummary  `json:"default_plan,omitempty"`
}

// GetPlans lists the plans (getPlans).
func (c *Client) GetPlans(ctx context.Context, includeAccounts bool) (PlansResult, error) {
	var q url.Values
	if includeAccounts {
		q = url.Values{"include_accounts": {"true"}}
	}
	var out PlansResult
	err := c.do(ctx, http.MethodGet, "/plans", q, nil, &out)
	return out, err
}

// PlanResult is what GetPlan returns.
type PlanResult struct {
	Plan            PlanDetail `json:"plan"`
	ServerKnowledge int64      `json:"server_knowledge"`
}

// GetPlan returns a whole plan, or what changed in it since lastKnowledge
// when that is set (getPlanById).
func (c *Client) GetPlan(ctx context.Context, planID string, lastKnowledge int64) (PlanResult, error) {
	var out PlanResult
	err := c.do(ctx, http.MethodGet, plan(planID), knowledge(nil, lastKnowledge), nil, &out)
	return out, err
}

// GetPlanSettings returns the formats of a plan (getPlanSettingsById).
func (c *Client) GetPlanSettings(ctx context.Context, planID string) (PlanSettings, error) {
	var out struct {
		Settings PlanSettings `json:"settings"`
	}
	err := c.do(ctx, http.MethodGet, plan(planID)+"/settings", nil, nil, &out)
	return out.Settings, err
}

// AccountsResult is what GetAccounts returns.
type AccountsResult struct {
	Accounts        []Account `json:"accounts"`
	ServerKnowledge int64     `json:"server_knowledge"`
}

// GetAccounts lists the accounts of a plan (getAccounts).
func (c *Client) GetAccounts(ctx context.Context, planID string, lastKnowledge int64) (AccountsResult, error) {
	var out AccountsResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/accounts", knowledge(nil, lastKnowledge), nil, &out)
	return out, err
}

// CreateAccount creates an account (createAccount).
func (c *Client) CreateAccount(ctx context.Context, planID string, body PostAccountWrapper) (Account, error) {
	var out struct {
		Account Account `json:"account"`
	}
	err := c.do(ctx, http.MethodPost, plan(planID)+"/accounts", nil, body, &out)
	return out.Account, err
}

// GetAccount returns one account (getAccountById).
func (c *Client) GetAccount(ctx context.Context, planID, accountID string) (Account, error) {
	var out struct {
		Account Account `json:"account"`
	}
	err := c.do(ctx, http.MethodGet, plan(planID)+"/accounts/"+seg(accountID), nil, nil, &out)
	return out.Account, err
}

// CategoriesResult is what GetCategories returns.
type CategoriesResult struct {
	CategoryGroups  []CategoryGroupWithCategories `json:"category_groups"`
	ServerKnowledge int64                         `json:"server_knowledge"`
}

// GetCategories lists the categories of a plan by group, with the amounts of
// the current month (getCategories).
func (c *Client) GetCategories(ctx context.Context, planID string, lastKnowledge int64) (CategoriesResult, error) {
	var out CategoriesResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/categories", knowledge(nil, lastKnowledge), nil, &out)
	return out, err
}

// CategoryResult is what changing a category returns.
type CategoryResult struct {
	Category        Category `json:"category"`
	ServerKnowledge int64    `json:"server_knowledge"`
}

// CreateCategory creates a category (createCategory).
func (c *Client) CreateCategory(ctx context.Context, planID string, body CategoryWrapper) (CategoryResult, error) {
	var out CategoryResult
	err := c.do(ctx, http.MethodPost, plan(planID)+"/categories", nil, body, &out)
	return out, err
}

// GetCategory returns one category with the amounts of the current month
// (getCategoryById).
func (c *Client) GetCategory(ctx context.Context, planID, categoryID string) (Category, error) {
	var out struct {
		Category Category `json:"category"`
	}
	err := c.do(ctx, http.MethodGet, plan(planID)+"/categories/"+seg(categoryID), nil, nil, &out)
	return out.Category, err
}

// UpdateCategory changes a category (updateCategory).
func (c *Client) UpdateCategory(ctx context.Context, planID, categoryID string, body CategoryWrapper) (CategoryResult, error) {
	var out CategoryResult
	err := c.do(ctx, http.MethodPatch, plan(planID)+"/categories/"+seg(categoryID), nil, body, &out)
	return out, err
}

// GetMonthCategory returns one category with the amounts of a month
// (getMonthCategoryById).
func (c *Client) GetMonthCategory(ctx context.Context, planID, month, categoryID string) (Category, error) {
	var out struct {
		Category Category `json:"category"`
	}
	err := c.do(ctx, http.MethodGet, plan(planID)+"/months/"+seg(month)+"/categories/"+seg(categoryID), nil, nil, &out)
	return out.Category, err
}

// UpdateMonthCategory sets the amount assigned to a category in a month
// (updateMonthCategory).
func (c *Client) UpdateMonthCategory(ctx context.Context, planID, month, categoryID string, body MonthCategoryWrapper) (CategoryResult, error) {
	var out CategoryResult
	err := c.do(ctx, http.MethodPatch, plan(planID)+"/months/"+seg(month)+"/categories/"+seg(categoryID), nil, body, &out)
	return out, err
}

// CategoryGroupResult is what changing a category group returns.
type CategoryGroupResult struct {
	CategoryGroup   CategoryGroup `json:"category_group"`
	ServerKnowledge int64         `json:"server_knowledge"`
}

// CreateCategoryGroup creates a category group (createCategoryGroup).
func (c *Client) CreateCategoryGroup(ctx context.Context, planID string, body CategoryGroupWrapper) (CategoryGroupResult, error) {
	var out CategoryGroupResult
	err := c.do(ctx, http.MethodPost, plan(planID)+"/category_groups", nil, body, &out)
	return out, err
}

// UpdateCategoryGroup renames a category group (updateCategoryGroup).
func (c *Client) UpdateCategoryGroup(ctx context.Context, planID, groupID string, body CategoryGroupWrapper) (CategoryGroupResult, error) {
	var out CategoryGroupResult
	err := c.do(ctx, http.MethodPatch, plan(planID)+"/category_groups/"+seg(groupID), nil, body, &out)
	return out, err
}

// PayeesResult is what GetPayees returns.
type PayeesResult struct {
	Payees          []Payee `json:"payees"`
	ServerKnowledge int64   `json:"server_knowledge"`
}

// GetPayees lists the payees of a plan (getPayees).
func (c *Client) GetPayees(ctx context.Context, planID string, lastKnowledge int64) (PayeesResult, error) {
	var out PayeesResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/payees", knowledge(nil, lastKnowledge), nil, &out)
	return out, err
}

// PayeeResult is what changing a payee returns.
type PayeeResult struct {
	Payee           Payee `json:"payee"`
	ServerKnowledge int64 `json:"server_knowledge"`
}

// CreatePayee creates a payee (createPayee).
func (c *Client) CreatePayee(ctx context.Context, planID string, body PostPayeeWrapper) (PayeeResult, error) {
	var out PayeeResult
	err := c.do(ctx, http.MethodPost, plan(planID)+"/payees", nil, body, &out)
	return out, err
}

// GetPayee returns one payee (getPayeeById).
func (c *Client) GetPayee(ctx context.Context, planID, payeeID string) (Payee, error) {
	var out struct {
		Payee Payee `json:"payee"`
	}
	err := c.do(ctx, http.MethodGet, plan(planID)+"/payees/"+seg(payeeID), nil, nil, &out)
	return out.Payee, err
}

// UpdatePayee changes a payee (updatePayee).
func (c *Client) UpdatePayee(ctx context.Context, planID, payeeID string, body PatchPayeeWrapper) (PayeeResult, error) {
	var out PayeeResult
	err := c.do(ctx, http.MethodPatch, plan(planID)+"/payees/"+seg(payeeID), nil, body, &out)
	return out, err
}

// DeletePayee deletes a payee; its transactions move to the replacement
// payee when one is given (deletePayee).
func (c *Client) DeletePayee(ctx context.Context, planID, payeeID, replacementID string) (PayeeResult, error) {
	var q url.Values
	if replacementID != "" {
		q = url.Values{"replacement_payee_id": {replacementID}}
	}
	var out PayeeResult
	err := c.do(ctx, http.MethodDelete, plan(planID)+"/payees/"+seg(payeeID), q, nil, &out)
	return out, err
}

// GetPayeeLocations lists the payee locations of a plan (getPayeeLocations).
func (c *Client) GetPayeeLocations(ctx context.Context, planID string) ([]PayeeLocation, error) {
	var out struct {
		PayeeLocations []PayeeLocation `json:"payee_locations"`
	}
	err := c.do(ctx, http.MethodGet, plan(planID)+"/payee_locations", nil, nil, &out)
	return out.PayeeLocations, err
}

// GetPayeeLocation returns one payee location (getPayeeLocationById).
func (c *Client) GetPayeeLocation(ctx context.Context, planID, locationID string) (PayeeLocation, error) {
	var out struct {
		PayeeLocation PayeeLocation `json:"payee_location"`
	}
	err := c.do(ctx, http.MethodGet, plan(planID)+"/payee_locations/"+seg(locationID), nil, nil, &out)
	return out.PayeeLocation, err
}

// GetPayeeLocationsByPayee lists the locations of one payee
// (getPayeeLocationsByPayee).
func (c *Client) GetPayeeLocationsByPayee(ctx context.Context, planID, payeeID string) ([]PayeeLocation, error) {
	var out struct {
		PayeeLocations []PayeeLocation `json:"payee_locations"`
	}
	err := c.do(ctx, http.MethodGet, plan(planID)+"/payees/"+seg(payeeID)+"/payee_locations", nil, nil, &out)
	return out.PayeeLocations, err
}

// MonthsResult is what GetMonths returns.
type MonthsResult struct {
	Months          []MonthSummary `json:"months"`
	ServerKnowledge int64          `json:"server_knowledge"`
}

// GetMonths lists the months of a plan (getPlanMonths).
func (c *Client) GetMonths(ctx context.Context, planID string, lastKnowledge int64) (MonthsResult, error) {
	var out MonthsResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/months", knowledge(nil, lastKnowledge), nil, &out)
	return out, err
}

// GetMonth returns one month with its categories (getPlanMonth). The month
// is the first day of a month as YYYY-MM-DD, or "current".
func (c *Client) GetMonth(ctx context.Context, planID, month string) (MonthDetail, error) {
	var out struct {
		Month MonthDetail `json:"month"`
	}
	err := c.do(ctx, http.MethodGet, plan(planID)+"/months/"+seg(month), nil, nil, &out)
	return out.Month, err
}

// MoneyMovementsResult is what the money movement listings return.
type MoneyMovementsResult struct {
	MoneyMovements  []MoneyMovement `json:"money_movements"`
	ServerKnowledge int64           `json:"server_knowledge"`
}

// GetMoneyMovements lists the money movements of a plan
// (getMoneyMovements).
func (c *Client) GetMoneyMovements(ctx context.Context, planID string) (MoneyMovementsResult, error) {
	var out MoneyMovementsResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/money_movements", nil, nil, &out)
	return out, err
}

// GetMoneyMovementsByMonth lists the money movements of one month
// (getMoneyMovementsByMonth).
func (c *Client) GetMoneyMovementsByMonth(ctx context.Context, planID, month string) (MoneyMovementsResult, error) {
	var out MoneyMovementsResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/months/"+seg(month)+"/money_movements", nil, nil, &out)
	return out, err
}

// MoneyMovementGroupsResult is what the money movement group listings return.
type MoneyMovementGroupsResult struct {
	MoneyMovementGroups []MoneyMovementGroup `json:"money_movement_groups"`
	ServerKnowledge     int64                `json:"server_knowledge"`
}

// GetMoneyMovementGroups lists the money movement groups of a plan
// (getMoneyMovementGroups).
func (c *Client) GetMoneyMovementGroups(ctx context.Context, planID string) (MoneyMovementGroupsResult, error) {
	var out MoneyMovementGroupsResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/money_movement_groups", nil, nil, &out)
	return out, err
}

// GetMoneyMovementGroupsByMonth lists the money movement groups of one month
// (getMoneyMovementGroupsByMonth).
func (c *Client) GetMoneyMovementGroupsByMonth(ctx context.Context, planID, month string) (MoneyMovementGroupsResult, error) {
	var out MoneyMovementGroupsResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/months/"+seg(month)+"/money_movement_groups", nil, nil, &out)
	return out, err
}

// TransactionFilter narrows the transaction listings. Empty fields are not
// sent.
type TransactionFilter struct {
	// SinceDate and UntilDate are YYYY-MM-DD, both inclusive.
	SinceDate string
	UntilDate string
	// Type is "uncategorized" or "unapproved".
	Type          string
	LastKnowledge int64
}

func (f TransactionFilter) query() url.Values {
	q := url.Values{}
	if f.SinceDate != "" {
		q.Set("since_date", f.SinceDate)
	}
	if f.UntilDate != "" {
		q.Set("until_date", f.UntilDate)
	}
	if f.Type != "" {
		q.Set("type", f.Type)
	}
	return knowledge(q, f.LastKnowledge)
}

// TransactionsResult is what the transaction listings return.
type TransactionsResult struct {
	Transactions    []TransactionDetail `json:"transactions"`
	ServerKnowledge int64               `json:"server_knowledge"`
}

// HybridTransactionsResult is what the listings by category and payee return.
type HybridTransactionsResult struct {
	Transactions    []HybridTransaction `json:"transactions"`
	ServerKnowledge int64               `json:"server_knowledge,omitempty"`
}

// GetTransactions lists the transactions of a plan (getTransactions).
func (c *Client) GetTransactions(ctx context.Context, planID string, f TransactionFilter) (TransactionsResult, error) {
	var out TransactionsResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/transactions", f.query(), nil, &out)
	return out, err
}

// CreateTransactions creates one transaction or several (createTransaction).
func (c *Client) CreateTransactions(ctx context.Context, planID string, body PostTransactionsWrapper) (SaveTransactionsResult, error) {
	var out SaveTransactionsResult
	err := c.do(ctx, http.MethodPost, plan(planID)+"/transactions", nil, body, &out)
	return out, err
}

// UpdateTransactions changes several transactions, each found by id or
// import_id (updateTransactions).
func (c *Client) UpdateTransactions(ctx context.Context, planID string, body PatchTransactionsWrapper) (SaveTransactionsResult, error) {
	var out SaveTransactionsResult
	err := c.do(ctx, http.MethodPatch, plan(planID)+"/transactions", nil, body, &out)
	return out, err
}

// ImportTransactions asks for an import from the linked accounts
// (importTransactions). The API deprecated it: it imports nothing and
// returns no ids.
func (c *Client) ImportTransactions(ctx context.Context, planID string) ([]string, error) {
	var out struct {
		TransactionIDs []string `json:"transaction_ids"`
	}
	err := c.do(ctx, http.MethodPost, plan(planID)+"/transactions/import", nil, nil, &out)
	return out.TransactionIDs, err
}

// TransactionResult is what reading or changing one transaction returns.
type TransactionResult struct {
	Transaction     TransactionDetail `json:"transaction"`
	ServerKnowledge int64             `json:"server_knowledge"`
}

// GetTransaction returns one transaction (getTransactionById).
func (c *Client) GetTransaction(ctx context.Context, planID, transactionID string) (TransactionResult, error) {
	var out TransactionResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/transactions/"+seg(transactionID), nil, nil, &out)
	return out, err
}

// UpdateTransaction changes one transaction (updateTransaction).
func (c *Client) UpdateTransaction(ctx context.Context, planID, transactionID string, body PutTransactionWrapper) (TransactionResult, error) {
	var out TransactionResult
	err := c.do(ctx, http.MethodPut, plan(planID)+"/transactions/"+seg(transactionID), nil, body, &out)
	return out, err
}

// DeleteTransaction deletes one transaction (deleteTransaction).
func (c *Client) DeleteTransaction(ctx context.Context, planID, transactionID string) (TransactionResult, error) {
	var out TransactionResult
	err := c.do(ctx, http.MethodDelete, plan(planID)+"/transactions/"+seg(transactionID), nil, nil, &out)
	return out, err
}

// GetTransactionsByAccount lists the transactions of one account
// (getTransactionsByAccount).
func (c *Client) GetTransactionsByAccount(ctx context.Context, planID, accountID string, f TransactionFilter) (TransactionsResult, error) {
	var out TransactionsResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/accounts/"+seg(accountID)+"/transactions", f.query(), nil, &out)
	return out, err
}

// GetTransactionsByCategory lists the transactions and subtransactions of one
// category (getTransactionsByCategory).
func (c *Client) GetTransactionsByCategory(ctx context.Context, planID, categoryID string, f TransactionFilter) (HybridTransactionsResult, error) {
	var out HybridTransactionsResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/categories/"+seg(categoryID)+"/transactions", f.query(), nil, &out)
	return out, err
}

// GetTransactionsByPayee lists the transactions and subtransactions of one
// payee (getTransactionsByPayee).
func (c *Client) GetTransactionsByPayee(ctx context.Context, planID, payeeID string, f TransactionFilter) (HybridTransactionsResult, error) {
	var out HybridTransactionsResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/payees/"+seg(payeeID)+"/transactions", f.query(), nil, &out)
	return out, err
}

// GetTransactionsByMonth lists the transactions of one month
// (getTransactionsByMonth).
func (c *Client) GetTransactionsByMonth(ctx context.Context, planID, month string, f TransactionFilter) (TransactionsResult, error) {
	var out TransactionsResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/months/"+seg(month)+"/transactions", f.query(), nil, &out)
	return out, err
}

// ScheduledTransactionsResult is what GetScheduledTransactions returns.
type ScheduledTransactionsResult struct {
	ScheduledTransactions []ScheduledTransactionDetail `json:"scheduled_transactions"`
	ServerKnowledge       int64                        `json:"server_knowledge"`
}

// GetScheduledTransactions lists the scheduled transactions of a plan
// (getScheduledTransactions).
func (c *Client) GetScheduledTransactions(ctx context.Context, planID string, lastKnowledge int64) (ScheduledTransactionsResult, error) {
	var out ScheduledTransactionsResult
	err := c.do(ctx, http.MethodGet, plan(planID)+"/scheduled_transactions", knowledge(nil, lastKnowledge), nil, &out)
	return out, err
}

// CreateScheduledTransaction creates a scheduled transaction
// (createScheduledTransaction).
func (c *Client) CreateScheduledTransaction(ctx context.Context, planID string, body ScheduledTransactionWrapper) (ScheduledTransactionDetail, error) {
	var out struct {
		ScheduledTransaction ScheduledTransactionDetail `json:"scheduled_transaction"`
	}
	err := c.do(ctx, http.MethodPost, plan(planID)+"/scheduled_transactions", nil, body, &out)
	return out.ScheduledTransaction, err
}

// GetScheduledTransaction returns one scheduled transaction
// (getScheduledTransactionById).
func (c *Client) GetScheduledTransaction(ctx context.Context, planID, id string) (ScheduledTransactionDetail, error) {
	var out struct {
		ScheduledTransaction ScheduledTransactionDetail `json:"scheduled_transaction"`
	}
	err := c.do(ctx, http.MethodGet, plan(planID)+"/scheduled_transactions/"+seg(id), nil, nil, &out)
	return out.ScheduledTransaction, err
}

// UpdateScheduledTransaction replaces a scheduled transaction
// (updateScheduledTransaction).
func (c *Client) UpdateScheduledTransaction(ctx context.Context, planID, id string, body ScheduledTransactionWrapper) (ScheduledTransactionDetail, error) {
	var out struct {
		ScheduledTransaction ScheduledTransactionDetail `json:"scheduled_transaction"`
	}
	err := c.do(ctx, http.MethodPut, plan(planID)+"/scheduled_transactions/"+seg(id), nil, body, &out)
	return out.ScheduledTransaction, err
}

// DeleteScheduledTransaction deletes a scheduled transaction
// (deleteScheduledTransaction).
func (c *Client) DeleteScheduledTransaction(ctx context.Context, planID, id string) (ScheduledTransactionDetail, error) {
	var out struct {
		ScheduledTransaction ScheduledTransactionDetail `json:"scheduled_transaction"`
	}
	err := c.do(ctx, http.MethodDelete, plan(planID)+"/scheduled_transactions/"+seg(id), nil, nil, &out)
	return out.ScheduledTransaction, err
}
