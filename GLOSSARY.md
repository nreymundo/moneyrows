# Moneyrows

Moneyrows describes personal spending, saving and cash movements from the perspective of one person across their personal accounts.

## Language

### Recording activity

**Transaction**:
One recorded financial event or portion of an event, with one positive amount, one **Transaction type**, one **Transaction date**, one **Counterparty** and one **Category**. Notes provide optional context.

**Transaction date**:
The local calendar date on which the financial event occurred. It determines which reporting periods include the **Transaction**.

**Creation timestamp**:
The instant a **Transaction** was first recorded, which can differ from when the event occurred.

**Counterparty**:
The person or organization on the other side of a **Transaction**. Merchant, source, refunding party and investment provider are roles of the same **Counterparty**.
_Avoid_: Store or vendor as a general term.

**Category**:
A personal classification of a **Transaction** by purpose or context, such as Groceries or Vacation.

**Category group**:
One of Income, Expense or Investment. It determines which **Transaction types** can use a **Category** and distinguishes identically named categories in different groups.

### Financial behaviour

**Transaction type**:
The classification that determines the direction of money and its effect on financial measures. The five types are **Income**, **Expense**, **Refund**, **Investment contribution** and **Investment withdrawal**.
_Avoid_: Category when referring to financial behaviour.

**Income**:
Money received as earnings or other personal receipts, including **Equity compensation** and tax refunds.

**Equity compensation**:
Proceeds from selling employer-granted shares received as compensation. Moneyrows recognizes these proceeds as **Income** on sale.

**Expense**:
Money spent on goods, services or other personal outgoings, before any **Refund**.

**Refund**:
Money returned by a merchant or reimbursed by a third party against an expense **Category**. A reimbursement is a **Refund** even when a different **Counterparty** paid it.

**Investment contribution**:
Personal funds moved into investments, including money saved in earlier periods.

**Investment withdrawal**:
Cash received from personally funded investments, including any gain or loss in the amount received.

### Measures over a period

**Gross expenses**:
The sum of **Expense** amounts.

**Net expenses**:
**Gross expenses** less **Refund** amounts. This is the default meaning of expenses in reports.

**Savings**:
Total **Income** less **Net expenses**. Investing retained money changes its allocation without changing how much was saved.

**Savings rate**:
**Savings** as a percentage of total **Income** for the same period.

**Cumulative savings**:
The running total of **Savings** starting at zero at the beginning of the selected period.

**Net investments**:
Total **Investment contribution** amounts less **Investment withdrawal** amounts. This measures money allocated to investments, independent of portfolio valuation.

**Net cash flow**:
**Savings** less **Net investments**. It describes recorded activity on transaction dates; bank settlement dates and opening balances are outside this measure.
_Avoid_: Account balance, net worth.
