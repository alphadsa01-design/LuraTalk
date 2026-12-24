package games

import "testing"

func TestTicTacToeUsesServerState(t *testing.T) {
	manager := NewGameManager()
	game := manager.StartGame("room", GameTicTacToe, "first", "second", nil)
	if game.Turn != "first" {
		t.Fatalf("initial turn is %s", game.Turn)
	}

	if _, err := manager.HandleAction("room", "second", "move", map[string]interface{}{"cell": 1.0}); err == nil {
		t.Fatal("accepted an out-of-turn move")
	}
	update, err := manager.HandleAction("room", "first", "move", map[string]interface{}{
		"cell": 0.0, "symbol": "O", "status": "won", "winner": "first", "board": []string{"X", "X", "X"},
	})
	if err != nil || update.Board != [9]string{"X"} || update.Status != "in_progress" || update.Winner != "" || update.Turn != "second" {
		t.Fatalf("invalid server result: %+v, %v", update, err)
	}
	if game.Board[0] != "" {
		t.Fatal("previous snapshot mutated")
	}
	manager.EndGame("room")
	if next, _ := manager.HandleAction("room", "first", "reset", nil); next != nil {
		t.Fatal("game survived room closure")
	}
}
