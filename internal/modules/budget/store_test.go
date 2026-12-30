package budget

import (
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"

	"synapta/internal/modules/event"
)

// newTestStore opens TEST_DATABASE_URL and applies the real migrations in an
// isolated schema. It is skipped unless the variable points to a disposable
// database:
//
//	TEST_DATABASE_URL=postgres://postgres:pass@127.0.0.1:15432/postgres?sslmode=disable \
//	go test ./internal/modules/budget -run TestReserve -v
func newTestStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL no seteado: tests de budget omitidos")
	}
	const schema = "budget_test"
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { admin.Close() })
	if _, err := admin.Exec(`DROP SCHEMA IF EXISTS ` + schema + ` CASCADE; CREATE SCHEMA ` + schema); err != nil {
		t.Fatalf("reset schema: %v", err)
	}

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	q := u.Query()
	q.Set("options", "-csearch_path="+schema)
	u.RawQuery = q.Encode()
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatalf("sql.Open schema: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	// Las migraciones reales que necesita el módulo: system (users), core (events), 00017, 00018 y 00019.
	applyMigration(t, db, "system", "00001_system.sql")
	for _, m := range []string{"00001_core.sql", "00017_project_budgets.sql", "00018_budget_hardening.sql", "00019_budget_overspend_range.sql"} {
		applyMigration(t, db, "tenant", m)
	}
	return NewStore(db), db
}

// applyMigration runs the Up section of a tenant migration.
func applyMigration(t *testing.T, db *sql.DB, dir, name string) {
	t.Helper()
	raw, err := os.ReadFile("../../../migrations/" + dir + "/" + name)
	if err != nil {
		t.Fatalf("migración %s: %v", name, err)
	}
	ddl := string(raw)
	if i := strings.Index(ddl, "-- +goose Down"); i >= 0 {
		ddl = ddl[:i]
	}
	var stmt strings.Builder
	for _, line := range strings.Split(ddl, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(strings.TrimSpace(line), "--") || strings.TrimSpace(line) == "" {
			continue
		}
		stmt.WriteString(line)
		stmt.WriteString("\n")
	}
	if _, err := db.Exec(stmt.String()); err != nil {
		t.Fatalf("aplicando %s: %v", name, err)
	}
}

// Con presupuesto de proyecto activo y presupuesto de usuario activo se debita
// solo el del proyecto. Si el del proyecto se desactiva, recién ahí se usa el
// del usuario. El presupuesto desactivado no recibe movimientos.
func TestReserveProjectBudgetHasPriorityOverUserBudget(t *testing.T) {
	store, db := newTestStore(t)

	var projectID string
	if err := db.QueryRow(`INSERT INTO events (name) VALUES ('proyecto budget test') RETURNING id`).Scan(&projectID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	const userID int64 = 42
	projBudget, err := store.Create(&CreateRequest{
		OwnerType: "project", OwnerID: projectID, AmountUSD: 100,
	}, 1)
	if err != nil {
		t.Fatalf("crear presupuesto de proyecto: %v", err)
	}
	userBudget, err := store.Create(&CreateRequest{
		OwnerType: "user", OwnerID: "42", AmountUSD: 20,
	}, 1)
	if err != nil {
		t.Fatalf("crear presupuesto de usuario: %v", err)
	}

	// 1) Ambos activos: gana el del proyecto. El del usuario queda intacto.
	res, err := store.Reserve(userID, projectID, "video", 10)
	if err != nil {
		t.Fatalf("reserva con proyecto activo: %v", err)
	}
	if res == nil || res.Blocked || res.ChargeID == "" {
		t.Fatalf("reserva inesperada: %+v", res)
	}
	if res.BudgetID != projBudget.ID {
		t.Fatalf("se debitó el presupuesto %s, se esperaba el del proyecto %s", res.BudgetID, projBudget.ID)
	}
	if bal := mustBudget(t, store, projBudget.ID).BalanceUSD; bal != 90 {
		t.Fatalf("saldo del proyecto = %v, se esperaba 90", bal)
	}
	if bal := mustBudget(t, store, userBudget.ID).BalanceUSD; bal != 20 {
		t.Fatalf("saldo del usuario = %v, se esperaba 20 (sin movimientos)", bal)
	}

	// 2) Proyecto desactivado: ahora se usa el del usuario.
	off := false
	if _, err := store.Update(projBudget.ID, &UpdateRequest{Active: &off, Reason: "desactivar para test"}, 1, false); err != nil {
		t.Fatalf("desactivar presupuesto de proyecto: %v", err)
	}
	res2, err := store.Reserve(userID, projectID, "video", 10)
	if err != nil {
		t.Fatalf("reserva con proyecto desactivado: %v", err)
	}
	if res2 == nil || res2.Blocked || res2.ChargeID == "" {
		t.Fatalf("reserva inesperada: %+v", res2)
	}
	if res2.BudgetID != userBudget.ID {
		t.Fatalf("se debitó el presupuesto %s, se esperaba el del usuario %s", res2.BudgetID, userBudget.ID)
	}
	if bal := mustBudget(t, store, userBudget.ID).BalanceUSD; bal != 10 {
		t.Fatalf("saldo del usuario = %v, se esperaba 10", bal)
	}
	if bal := mustBudget(t, store, projBudget.ID).BalanceUSD; bal != 90 {
		t.Fatalf("saldo del proyecto desactivado = %v, se esperaba 90 (sin movimientos nuevos)", bal)
	}
	var projMoves int
	if err := db.QueryRow(`SELECT COUNT(*) FROM budget_movements WHERE budget_id = $1 AND kind = 'debit'`, projBudget.ID).Scan(&projMoves); err != nil {
		t.Fatal(err)
	}
	if projMoves != 1 {
		t.Fatalf("debits del proyecto desactivado = %d, se esperaba 1 (el de la primera reserva)", projMoves)
	}
}

// Un cambio de configuración sin motivo igual queda registrado con actor y un
// motivo automático que indica el campo cambiado. Repetir los mismos valores no
// genera otra fila.
func TestUpdateRecordsConfigChangeWithActorAndReason(t *testing.T) {
	store, db := newTestStore(t)
	b, err := store.Create(&CreateRequest{OwnerType: "user", OwnerID: "77", AmountUSD: 50}, 1)
	if err != nil {
		t.Fatal(err)
	}
	f := false
	if _, err := store.Update(b.ID, &UpdateRequest{Transferable: &f}, 7, false); err != nil {
		t.Fatalf("update transferable: %v", err)
	}
	var actor int64
	var reason string
	var amount float64
	if err := db.QueryRow(`SELECT actor_user_id, reason, amount_usd FROM budget_movements
		WHERE budget_id = $1 AND kind = 'adjustment' ORDER BY created_at DESC LIMIT 1`, b.ID).Scan(&actor, &reason, &amount); err != nil {
		t.Fatalf("movimiento de auditoría: %v", err)
	}
	if actor != 7 || amount != 0 || !strings.Contains(reason, "transferible") {
		t.Fatalf("auditoría inesperada: actor=%d amount=%v reason=%q", actor, amount, reason)
	}
	var before int
	_ = db.QueryRow(`SELECT COUNT(*) FROM budget_movements WHERE budget_id = $1`, b.ID).Scan(&before)
	if _, err := store.Update(b.ID, &UpdateRequest{Transferable: &f}, 7, false); err != nil {
		t.Fatalf("update repetido: %v", err)
	}
	var after int
	_ = db.QueryRow(`SELECT COUNT(*) FROM budget_movements WHERE budget_id = $1`, b.ID).Scan(&after)
	if after != before {
		t.Fatalf("un update sin cambios agregó movimientos: %d -> %d", before, after)
	}
}

// Captura y reembolso guardan el project_id del cargo en sus movimientos.
func TestCaptureAndRefundKeepProjectID(t *testing.T) {
	store, db := newTestStore(t)
	var projectID string
	if err := db.QueryRow(`INSERT INTO events (name) VALUES ('proyecto project_id test') RETURNING id`).Scan(&projectID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	b, err := store.Create(&CreateRequest{OwnerType: "project", OwnerID: projectID, AmountUSD: 100}, 1)
	if err != nil {
		t.Fatal(err)
	}
	res, err := store.Reserve(5, projectID, "video", 10)
	if err != nil || res == nil || res.ChargeID == "" {
		t.Fatalf("reserva 1: %v %+v", err, res)
	}
	if err := store.AttachTask(res.ChargeID, "task-cap"); err != nil {
		t.Fatal(err)
	}
	if err := store.SettleByTask("task-cap", "succeeded", 15); err != nil {
		t.Fatal(err)
	}
	assertMoveProject(t, db, b.ID, "task-cap", "capture", projectID)

	res2, err := store.Reserve(5, projectID, "video", 5)
	if err != nil || res2 == nil || res2.ChargeID == "" {
		t.Fatalf("reserva 2: %v %+v", err, res2)
	}
	if err := store.AttachTask(res2.ChargeID, "task-ref"); err != nil {
		t.Fatal(err)
	}
	if err := store.SettleByTask("task-ref", "failed", 0); err != nil {
		t.Fatal(err)
	}
	assertMoveProject(t, db, b.ID, "task-ref", "refund", projectID)

	// Reembolso de una reserva que nunca llegó al proveedor (sin tarea).
	res3, err := store.Reserve(5, projectID, "video", 4)
	if err != nil || res3 == nil || res3.ChargeID == "" {
		t.Fatalf("reserva 3: %v %+v", err, res3)
	}
	if err := store.Refund(res3.ChargeID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM budget_movements WHERE budget_id = $1 AND kind = 'refund' AND project_id = $2 AND task_id = ''`, b.ID, projectID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("reembolso sin tarea con project_id = %d, se esperaba 1", n)
	}
}

func assertMoveProject(t *testing.T, db *sql.DB, budgetID, taskID, kind, projectID string) {
	t.Helper()
	var got string
	if err := db.QueryRow(`SELECT COALESCE(project_id::text,'') FROM budget_movements
		WHERE budget_id = $1 AND task_id = $2 AND kind = $3 ORDER BY created_at DESC LIMIT 1`, budgetID, taskID, kind).Scan(&got); err != nil {
		t.Fatalf("movimiento %s/%s: %v", kind, taskID, err)
	}
	if got != projectID {
		t.Fatalf("project_id en %s = %q, se esperaba %q", kind, got, projectID)
	}
}

// Una transferencia se rechaza si el origen o el destino está desactivado.
func TestTransferRequiresActiveBudgets(t *testing.T) {
	store, _ := newTestStore(t)
	a, err := store.Create(&CreateRequest{OwnerType: "user", OwnerID: "501", AmountUSD: 100}, 1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.Create(&CreateRequest{OwnerType: "user", OwnerID: "502", AmountUSD: 50}, 1)
	if err != nil {
		t.Fatal(err)
	}
	off, on := false, true
	if _, err := store.Update(b.ID, &UpdateRequest{Active: &off}, 1, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Transfer(a.ID, b.ID, 10, 1, "test"); err == nil {
		t.Fatal("transferencia a destino desactivado debe fallar")
	}
	if _, err := store.Update(b.ID, &UpdateRequest{Active: &on}, 1, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(a.ID, &UpdateRequest{Active: &off}, 1, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Transfer(a.ID, b.ID, 10, 1, "test"); err == nil {
		t.Fatal("transferencia desde origen desactivado debe fallar")
	}
	if _, err := store.Update(a.ID, &UpdateRequest{Active: &on}, 1, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Transfer(a.ID, b.ID, 10, 1, "test"); err != nil {
		t.Fatalf("transferencia con ambos activos: %v", err)
	}
	if bal := mustBudget(t, store, a.ID).BalanceUSD; bal != 90 {
		t.Fatalf("saldo origen = %v, quería 90", bal)
	}
	if bal := mustBudget(t, store, b.ID).BalanceUSD; bal != 60 {
		t.Fatalf("saldo destino = %v, quería 60", bal)
	}
}

// Un dueño no puede tener dos presupuestos activos a la vez.
func TestOneActiveBudgetPerOwner(t *testing.T) {
	store, _ := newTestStore(t)
	first, err := store.Create(&CreateRequest{OwnerType: "project", OwnerID: "proj-dup", AmountUSD: 100}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(&CreateRequest{OwnerType: "project", OwnerID: "proj-dup", AmountUSD: 50}, 1); err == nil {
		t.Fatal("segundo presupuesto activo del mismo proyecto debe fallar")
	}
	unassigned, err := store.Create(&CreateRequest{AmountUSD: 30}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AssignOwner(unassigned.ID, "project", "proj-dup"); err == nil {
		t.Fatal("asignar a proyecto con presupuesto activo debe fallar")
	}
	// Se puede desactivar el primero, crear otro y no reactivar el primero.
	off, on := false, true
	if _, err := store.Update(first.ID, &UpdateRequest{Active: &off}, 1, false); err != nil {
		t.Fatal(err)
	}
	second, err := store.Create(&CreateRequest{OwnerType: "project", OwnerID: "proj-dup", AmountUSD: 50}, 1)
	if err != nil {
		t.Fatalf("crear con el anterior desactivado: %v", err)
	}
	if _, err := store.Update(first.ID, &UpdateRequest{Active: &on}, 1, false); err == nil {
		t.Fatal("reactivar el primero con otro activo debe fallar")
	}
	if err := store.AssignOwner(unassigned.ID, "project", "proj-dup"); err == nil {
		t.Fatal("asignar con otro activo debe fallar")
	}
	_ = second
}

// Proyecto + presupuesto (creado o asignado) van en una sola transacción: si
// falla la asignación, el proyecto no queda creado ni siquiera como borrado.
func TestCreateEventWithBudgetIsAtomic(t *testing.T) {
	store, db := newTestStore(t)
	evSvc := event.NewService(event.NewStore(db))
	evSvc.SetBudget(NewService(store))

	ev, err := evSvc.CreateEvent(&event.CreateEventRequest{
		Name: "proyecto tx ok", NewBudget: &event.BudgetDraft{AmountUSD: 100}, ActorUserID: 9,
	})
	if err != nil {
		t.Fatalf("crear proyecto con presupuesto: %v", err)
	}
	var budgetID string
	if err := db.QueryRow(`SELECT id FROM budgets WHERE owner_type = 'project' AND owner_id = $1`, ev.ID).Scan(&budgetID); err != nil {
		t.Fatalf("presupuesto del proyecto no creado: %v", err)
	}

	// Reusar un presupuesto ya asignado falla y revierte el proyecto completo.
	var before int
	_ = db.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&before)
	if _, err := evSvc.CreateEvent(&event.CreateEventRequest{
		Name: "proyecto tx fail", BudgetID: budgetID, ActorUserID: 9,
	}); err == nil {
		t.Fatal("asignar un presupuesto ya asignado debe fallar")
	}
	var after, failed int
	_ = db.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&after)
	_ = db.QueryRow(`SELECT COUNT(*) FROM events WHERE name = 'proyecto tx fail'`).Scan(&failed)
	if after != before || failed != 0 {
		t.Fatalf("el evento fallido quedó en la base: before=%d after=%d failed=%d", before, after, failed)
	}

	// Borrar el proyecto desactiva su presupuesto con auditoría.
	if err := evSvc.SoftDeleteEvent(ev.ID, 9); err != nil {
		t.Fatalf("soft delete proyecto: %v", err)
	}
	if b := mustBudget(t, store, budgetID); b.Active {
		t.Fatal("el presupuesto del proyecto borrado quedó activo")
	}
	var actor int64
	var reason string
	if err := db.QueryRow(`SELECT actor_user_id, reason FROM budget_movements WHERE budget_id = $1 AND reason LIKE 'proyecto eliminado%' ORDER BY created_at DESC LIMIT 1`, budgetID).Scan(&actor, &reason); err != nil {
		t.Fatalf("movimiento de desactivación: %v", err)
	}
	if actor != 9 {
		t.Fatalf("actor del movimiento = %d, quería 9", actor)
	}
}

// Las alertas de umbral se evalúan también en recarga, ajuste y transferencia,
// y cada regla avisa por su canal configurado.
func TestThresholdAlertsOnAdjustAllocateTransferAndChannel(t *testing.T) {
	store, _ := newTestStore(t)
	svc := NewService(store)
	type sent struct{ channel, title string }
	var calls []sent
	svc.SetChannelNotifier(func(channel, title, body string, data map[string]string) {
		calls = append(calls, sent{channel, title})
	})

	a, err := store.Create(&CreateRequest{OwnerType: "user", OwnerID: "601", AmountUSD: 100}, 1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.Create(&CreateRequest{OwnerType: "user", OwnerID: "602", AmountUSD: 50}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAlertRule(a.ID, 90, "chan-a"); err != nil {
		t.Fatal(err)
	}
	// B arranca en 20 de 50 (40%) para que la transferencia entrante lo deje
	// todavía por debajo del 90% pero con saldo distinto, y avise por chan-b.
	if err := store.Adjust(b.ID, -30, 1, "preajuste"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAlertRule(b.ID, 90, "chan-b"); err != nil {
		t.Fatal(err)
	}

	// Ajuste negativo: A baja a 80 de 100 (80% <= 90%) -> avisa por chan-a.
	if err := svc.Adjust(a.ID, -20, 1, "ajuste test"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].channel != "chan-a" {
		t.Fatalf("alerta tras ajuste: %+v", calls)
	}

	// Recarga: A vuelve a 100 (100% > 90%) -> no avisa y resetea el estado.
	if err := svc.Allocate(a.ID, 20, 1, "recarga test"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("la recarga no debía avisar: %+v", calls)
	}

	// Transferencia: A baja a 75 -> avisa por chan-a; B sube a 45 de 50 (90% <= 90%) -> avisa por chan-b.
	if err := svc.Transfer(a.ID, b.ID, 25, 1, "transfer test"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 {
		t.Fatalf("alertas tras transferencia: %+v", calls)
	}
	if calls[1].channel != "chan-a" || calls[2].channel != "chan-b" {
		t.Fatalf("canales de alerta inesperados: %+v", calls)
	}
}

// Una transferencia alerta al destino aunque no tenga estado previo, no repite
// el aviso si el saldo no cambia, y el reset al subir del umbral permite avisar
// de nuevo en la siguiente caída. Un destino sin reglas no genera avisos.
func TestTransferAlertDestinationResetAndNoDuplicates(t *testing.T) {
	store, db := newTestStore(t)
	svc := NewService(store)
	type sent struct{ channel, title string }
	var calls []sent
	svc.SetChannelNotifier(func(channel, title, body string, data map[string]string) {
		calls = append(calls, sent{channel, title})
	})

	a, err := store.Create(&CreateRequest{OwnerType: "user", OwnerID: "701", AmountUSD: 100}, 1)
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.Create(&CreateRequest{OwnerType: "user", OwnerID: "702", AmountUSD: 100}, 1)
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Create(&CreateRequest{OwnerType: "user", OwnerID: "703", AmountUSD: 100}, 1)
	if err != nil {
		t.Fatal(err)
	}
	// C arranca en 50 de 100 antes de tener regla, para que la transferencia
	// entrante lo deje en 75 (<= 80%) y sea su primer aviso (sin estado previo).
	if err := store.Adjust(c.ID, -50, 1, "preajuste"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAlertRule(c.ID, 80, "chan-c"); err != nil {
		t.Fatal(err)
	}

	// Destino sin reglas: no avisa.
	if err := svc.Transfer(a.ID, d.ID, 5, 1, "sin reglas"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 {
		t.Fatalf("un presupuesto sin reglas no debe avisar: %+v", calls)
	}

	// Destino con regla y sin estado previo: 50 + 25 = 75 de 100 (75% <= 80%) avisa una vez.
	if err := svc.Transfer(a.ID, c.ID, 25, 1, "entrada inicial"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].channel != "chan-c" {
		t.Fatalf("alerta al destino sin estado previo: %+v", calls)
	}

	// Re-evaluar con el mismo saldo no repite el aviso.
	svc.checkThresholds(c.ID)
	if len(calls) != 1 {
		t.Fatalf("aviso repetido con el mismo saldo: %+v", calls)
	}

	// Recarga: 85 de 100 => 85% > 80% resetea el estado sin avisar.
	if err := svc.Allocate(c.ID, 10, 1, "recarga"); err != nil {
		t.Fatal(err)
	}
	var firedAt sql.NullTime
	if err := db.QueryRow(`SELECT fired_at FROM budget_alert_state WHERE budget_id = $1`, c.ID).Scan(&firedAt); err != nil {
		t.Fatalf("estado de alerta tras reset: %v", err)
	}
	if firedAt.Valid || len(calls) != 1 {
		t.Fatalf("el reset debía limpiar fired_at sin avisar: fired=%v calls=%+v", firedAt, calls)
	}

	// Transferencia de salida: 75 de 100 => vuelve a avisar tras el reset.
	if err := svc.Transfer(c.ID, a.ID, 10, 1, "caida tras reset"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[1].channel != "chan-c" {
		t.Fatalf("alerta tras reset: %+v", calls)
	}
	svc.checkThresholds(c.ID)
	if len(calls) != 2 {
		t.Fatalf("aviso repetido tras el reset con el mismo saldo: %+v", calls)
	}

	// Nueva caída con otro saldo (70 de 100): avisa otra vez, una sola vez.
	if err := svc.Transfer(c.ID, a.ID, 5, 1, "nueva caida"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 || calls[2].channel != "chan-c" {
		t.Fatalf("alerta con saldo distinto: %+v", calls)
	}
	svc.checkThresholds(c.ID)
	if len(calls) != 3 {
		t.Fatalf("aviso repetido con saldo distinto sin cambios: %+v", calls)
	}
}

// El sobregiro solo admite valores de 0 a 100: crear o editar con 101 % se
// rechaza, y la base también rechaza el valor por CHECK.
func TestOverspendCapPctRangeRejects101(t *testing.T) {
	store, db := newTestStore(t)

	badCreate := 101.0
	if _, err := store.Create(&CreateRequest{OwnerType: "user", OwnerID: "801", AmountUSD: 100, OverspendCapPct: &badCreate}, 1); err == nil {
		t.Fatal("crear con overspend_cap_pct 101 debe fallar")
	}
	maxCreate := 100.0
	b, err := store.Create(&CreateRequest{OwnerType: "user", OwnerID: "801", AmountUSD: 100, OverspendCapPct: &maxCreate}, 1)
	if err != nil {
		t.Fatalf("crear con overspend_cap_pct 100: %v", err)
	}

	badUpdate := 101.0
	if _, err := store.Update(b.ID, &UpdateRequest{OverspendCapPct: &badUpdate}, 1, false); err == nil {
		t.Fatal("editar con overspend_cap_pct 101 debe fallar")
	}
	negUpdate := -1.0
	if _, err := store.Update(b.ID, &UpdateRequest{OverspendCapPct: &negUpdate}, 1, false); err == nil {
		t.Fatal("editar con overspend_cap_pct -1 debe fallar")
	}

	// La restricción de la base también rechaza el valor directo.
	if _, err := db.Exec(`INSERT INTO budgets (amount_usd, overspend_cap_pct) VALUES (100, 101)`); err == nil {
		t.Fatal("la base debe rechazar overspend_cap_pct 101")
	}
}

func mustBudget(t *testing.T, s *Store, id string) *Budget {
	t.Helper()
	b, err := s.GetByID(id)
	if err != nil || b == nil {
		t.Fatalf("get budget %s: %v", id, err)
	}
	return b
}
