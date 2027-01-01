import { useEffect, useState } from "react";
import { Check, Loader2, XCircle } from "lucide-react";
import { useNavigate, useParams, useSearchParams } from "react-router";
import { apiFetch } from "@/utils/apiFetch";

export default function SpinnerToCheckPage() {
  const [status, setStatus] = useState<"loading" | "success" | "failure">(
    "loading",
  );
  const { boardId } = useParams();
  const [searchParams] = useSearchParams();
  const token = searchParams.get("token");
  const navigate = useNavigate();

  useEffect(() => {
    (async () => {
      if (!token || !boardId) {
        setStatus("failure");
        return;
      }

      const res = await apiFetch(`/api/boards/${boardId}/invite/accept`, {
        // Whoever is signed in accepts it.
        owner: null,
        method: "POST",
        headers: {
          "Content-Type": "application/json",
        },
        body: JSON.stringify({
          token,
        }),
      });

      if (!res.ok) {
        setStatus("failure");
        return;
      }

      setStatus("success");
      navigate(`/boards/${boardId}`);
    })();
  }, [boardId, navigate, token]);

  return (
    <div className="min-h-screen flex items-center justify-center bg-background">
      <div className="flex items-center gap-4">
        {status === "loading" ? (
          <Loader2 className="h-16 w-16 animate-spin text-link" />
        ) : status === "success" ? (
          <Check className="h-16 w-16 text-success" />
        ) : (
          <XCircle className="h-16 w-16 text-destructive" />
        )}
        <div>
          <p className="text-lg font-semibold text-foreground">
            {status ? "Done!" : "Loading..."}
          </p>
          <p className="">
            {status === "loading"
              ? "Accepting invite"
              : status === "success"
                ? "Redirecting you to the invited board"
                : "Error accepting invite"}
          </p>
        </div>
      </div>
    </div>
  );
}
