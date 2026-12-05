package ynab

import (
	"os"
	"reflect"
	"regexp"
	"testing"
)

// operations maps every operationId of the API to the Client method that
// calls it.
var operations = map[string]string{
	"getUser":                       "GetUser",
	"getPlans":                      "GetPlans",
	"getPlanById":                   "GetPlan",
	"getPlanSettingsById":           "GetPlanSettings",
	"getAccounts":                   "GetAccounts",
	"createAccount":                 "CreateAccount",
	"getAccountById":                "GetAccount",
	"getCategories":                 "GetCategories",
	"createCategory":                "CreateCategory",
	"getCategoryById":               "GetCategory",
	"updateCategory":                "UpdateCategory",
	"getMonthCategoryById":          "GetMonthCategory",
	"updateMonthCategory":           "UpdateMonthCategory",
	"createCategoryGroup":           "CreateCategoryGroup",
	"updateCategoryGroup":           "UpdateCategoryGroup",
	"getPayees":                     "GetPayees",
	"createPayee":                   "CreatePayee",
	"getPayeeById":                  "GetPayee",
	"updatePayee":                   "UpdatePayee",
	"deletePayee":                   "DeletePayee",
	"getPayeeLocations":             "GetPayeeLocations",
	"getPayeeLocationById":          "GetPayeeLocation",
	"getPayeeLocationsByPayee":      "GetPayeeLocationsByPayee",
	"getPlanMonths":                 "GetMonths",
	"getPlanMonth":                  "GetMonth",
	"getMoneyMovements":             "GetMoneyMovements",
	"getMoneyMovementsByMonth":      "GetMoneyMovementsByMonth",
	"getMoneyMovementGroups":        "GetMoneyMovementGroups",
	"getMoneyMovementGroupsByMonth": "GetMoneyMovementGroupsByMonth",
	"getTransactions":               "GetTransactions",
	"createTransaction":             "CreateTransactions",
	"updateTransactions":            "UpdateTransactions",
	"importTransactions":            "ImportTransactions",
	"getTransactionById":            "GetTransaction",
	"updateTransaction":             "UpdateTransaction",
	"deleteTransaction":             "DeleteTransaction",
	"getTransactionsByAccount":      "GetTransactionsByAccount",
	"getTransactionsByCategory":     "GetTransactionsByCategory",
	"getTransactionsByPayee":        "GetTransactionsByPayee",
	"getTransactionsByMonth":        "GetTransactionsByMonth",
	"getScheduledTransactions":      "GetScheduledTransactions",
	"createScheduledTransaction":    "CreateScheduledTransaction",
	"getScheduledTransactionById":   "GetScheduledTransaction",
	"updateScheduledTransaction":    "UpdateScheduledTransaction",
	"deleteScheduledTransaction":    "DeleteScheduledTransaction",
}

// TestEveryOperationHasAMethod compares the operations of the OpenAPI spec in
// testdata (https://api.ynab.com/papi/open_api_spec.yaml) with the client.
func TestEveryOperationHasAMethod(t *testing.T) {
	spec, err := os.ReadFile("testdata/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	ids := regexp.MustCompile(`(?m)^\s+operationId:\s*(\S+)`).FindAllSubmatch(spec, -1)
	if len(ids) == 0 {
		t.Fatal("no operations in the spec")
	}
	seen := map[string]bool{}
	client := reflect.TypeFor[*Client]()
	for _, m := range ids {
		id := string(m[1])
		seen[id] = true
		method, ok := operations[id]
		if !ok {
			t.Errorf("operation %s has no method", id)
			continue
		}
		if _, ok := client.MethodByName(method); !ok {
			t.Errorf("operation %s: Client has no method %s", id, method)
		}
	}
	for id := range operations {
		if !seen[id] {
			t.Errorf("operation %s is no longer in the spec", id)
		}
	}
}
